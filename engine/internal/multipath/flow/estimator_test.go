package flow

import (
	"testing"
	"time"
)

func TestArrivalCostAndBackpressure(t *testing.T) {
	fast := estimator{rate: 10e6, rtt: 40 * time.Millisecond}
	slow := estimator{rate: 2.5e6, rtt: 100 * time.Millisecond}
	a, _ := fast.cost(16 << 10)
	b, _ := slow.cost(16 << 10)
	if a >= b {
		t.Fatal("fresh queue should prefer fast path", a, b)
	}
	fast.assigned = 900000 // 500k in flight, 400k queue
	if delay, _ := fast.cost(16 << 10); delay <= b {
		t.Fatal("ignoring serialization time", delay, b)
	}
	fast.assigned = 4 << 20
	if _, full := fast.cost(1024); !full {
		t.Fatal("no flight bound")
	}
	fast.arrived = fast.assigned
	if delay, full := fast.cost(16 << 10); delay != a || full {
		t.Fatal("stale queue")
	}
}

func TestFeedbackCannotReleaseCredit(t *testing.T) {
	var e estimator
	now := time.Unix(0, 0)
	e.start(30*time.Millisecond, 3e6)
	e.assigned = 2 << 20
	if err := e.feedback(now, 0, 30*time.Millisecond, 0); err != nil {
		t.Fatal(err)
	}
	if err := e.feedback(now.Add(110*time.Millisecond), 1<<20, 30*time.Millisecond, 0); err != nil {
		t.Fatal(err)
	}
	if e.rate != 3e6 {
		t.Fatal("not constrained by sender rate", e.rate)
	}
	if e.feedback(now, 32, 0, 0) == nil || e.feedback(now, 3<<20, 0, 0) == nil {
		t.Fatal("invalid receipt offset")
	}
	e.assigned = e.arrived
	if err := e.feedback(now.Add(time.Minute), e.arrived, 30*time.Millisecond, 0); err != nil || e.rate != 3e6 {
		t.Fatal("wrong idle estimate", err, e)
	}
}

func TestEstimatorSlowPath(t *testing.T) {
	// DATA arrives a block at a time. Some control snapshots report the
	// same cumulative offset and no 100 ms interval delivers 32 KiB.
	var e estimator
	const rtt = 12 * time.Millisecond
	e.start(rtt, 0)
	start := time.Unix(0, 0)
	for i := 0; i <= 40; i++ {
		offset := uint64(i/2) * (16 << 10)
		e.assigned = offset + 128<<10
		if err := e.feedback(start.Add(time.Duration(i)*100*time.Millisecond), offset, rtt, 0); err != nil {
			t.Fatal(err)
		}
		if i < 4 && e.rate != 2.5e6 {
			t.Fatalf("accepted a partial sample at step %d: %g", i, e.rate)
		}
	}
	const observed = 81920 // one 16 KiB frame per 200 ms
	if e.rate < observed || e.rate > 2*observed {
		t.Fatalf("failed to learn slow path: %g bytes/s", e.rate)
	}
}

func TestEstimatorIgnoresIdleAndSparseTraffic(t *testing.T) {
	var e estimator
	const rtt = 25 * time.Millisecond
	e.start(rtt, 0)
	before := e.rate
	start := time.Unix(0, 0)
	report := func(at time.Duration, arrived, pending uint64) {
		t.Helper()
		e.assigned = arrived + pending
		if err := e.feedback(start.Add(at), arrived, rtt, 0); err != nil {
			t.Fatal(err)
		}
		if e.rate != before {
			t.Fatalf("learned application idle time at %v: %g", at, e.rate)
		}
	}
	report(0, 0, 32<<10)
	report(10*time.Millisecond, 16<<10, 16<<10)
	report(20*time.Millisecond, 32<<10, 0)
	// A burst after a completely drained path must start a fresh sample,
	// even if no control snapshot was received during the idle interval.
	report(time.Second, 64<<10, 128<<10)
	for i := 0; i <= 8; i++ {
		report(time.Second+time.Duration(i+1)*100*time.Millisecond, (176+uint64(i)*8)<<10, 16<<10)
	}
	// A large assignment just before the next report does not make
	// the preceding application-limited interval a capacity sample.
	report(2*time.Second, 272<<10, 128<<10)
}

func TestEstimatorFastPathWindow(t *testing.T) {
	var e estimator
	const rtt = 150 * time.Millisecond
	e.start(rtt, 0)
	start := time.Unix(0, 0)
	e.assigned = 1 << 20
	for _, ms := range []int{0, 100, 150} {
		if err := e.feedback(start.Add(time.Duration(ms)*time.Millisecond), uint64(ms)*5000, rtt, 0); err != nil {
			t.Fatal(err)
		}
		if ms < 150 && e.rate != 2.5e6 {
			t.Fatal("accepted a sample shorter than one RTT", e.rate)
		}
	}
	if e.rate != 4.25e6 {
		t.Fatal("fast sample did not increase rate at one RTT", e.rate)
	}
}

func TestAdaptiveFlightAfterCapacityDrop(t *testing.T) {
	const chunk = 16 << 10
	const rtt = 40 * time.Millisecond
	var e estimator
	e.start(rtt, 0)
	start := time.Unix(0, 0)
	for i := range 6 {
		// A saturated interface suddenly delivers 128 KiB/s.
		offset := uint64(i * minSampleBytes)
		e.assigned = offset + 128<<10
		if err := e.feedback(start.Add(time.Duration(i)*250*time.Millisecond), offset, rtt, 0); err != nil {
			t.Fatal(err)
		}
	}
	if e.rate > 256<<10 {
		t.Fatal("stale fast-path estimate", e.rate)
	}
	e.assigned = e.arrived + minSampleBytes + chunk
	if _, full := e.adaptiveCost(chunk); !full {
		t.Fatal("allowed a long queue behind a slow interface")
	}
	if _, full := e.cost(chunk); full {
		t.Fatal("changed the ETA or repair window")
	}
	e.assigned -= chunk
	if _, full := e.adaptiveCost(chunk); full {
		t.Fatal("no room for the next capacity sample")
	}
}

func TestAdaptiveRateRecoversFromDrainedBursts(t *testing.T) {
	const chunk = 16 << 10
	e := estimator{rate: 128 << 10, rtt: 40 * time.Millisecond}
	now := time.Unix(0, 0)
	// The path recovers to several Mbit/s. A full queue smaller than a
	// 64 KiB SYNC interval can be acknowledged in a single snapshot.
	for range 8 {
		for {
			_, full := e.adaptiveCost(chunk)
			if full {
				break
			}
			e.assign(chunk, now, true)
		}
		now = now.Add(80 * time.Millisecond)
		if err := e.feedback(now, e.assigned, e.rtt, 0); err != nil {
			t.Fatal(err)
		}
	}
	if e.rate < 512<<10 {
		t.Fatalf("repeated saturated bursts left the old slow estimate: %.0f bytes/s", e.rate)
	}
	t.Logf("recovered from 131072 to %.0f bytes/s", e.rate)
}

func TestAdaptiveBurstSampleBounds(t *testing.T) {
	const prior = 128 << 10
	start := time.Unix(100, 0)
	for _, tc := range []struct {
		name     string
		adaptive bool
		cap      int64
		bytes    uint64
		elapsed  time.Duration
		want     float64
	}{
		{"growth bounded", true, 0, 48 << 10, 20 * time.Millisecond, 2 * prior},
		{"legacy or repair", false, 0, 48 << 10, 20 * time.Millisecond, prior},
		{"paced path", true, prior, 48 << 10, 20 * time.Millisecond, prior},
		{"sparse read", true, 0, 8 << 10, 20 * time.Millisecond, prior},
		{"idle time cannot lower estimate", true, 0, 48 << 10, time.Second, prior},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := estimator{rate: prior, cap: tc.cap, rtt: 20 * time.Millisecond}
			e.assign(tc.bytes, start, tc.adaptive)
			if err := e.feedback(start.Add(tc.elapsed), tc.bytes, e.rtt, 0); err != nil {
				t.Fatal(err)
			}
			if e.rate != tc.want || !e.burstStart.IsZero() {
				t.Fatal("unexpected burst estimate", e)
			}
		})
	}
}
