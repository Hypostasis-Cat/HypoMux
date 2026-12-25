package proxy

import (
	"testing"
	"time"
)

func TestElasticRefillTrial(t *testing.T) {
	for _, tc := range []struct {
		name string
		fast uint64
		want int
	}{
		{"higher total", 40e6, 0}, {"unchanged total", 34e6, 1}, {"lower total", 32e6, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			a, links := reversalFixture(now)
			a.state, a.allocations, a.slotSamples = "adapting", 12, 5
			a.elastic.samples[0].rate = 32e6
			a.elastic.samples[1].rate = 10e6
			a.slots[0] = tcpOccupancy{open: 4, bytes: 32e6}
			a.slots[1] = tcpOccupancy{open: 2, bytes: 10e6}
			tick := func() { now = now.Add(time.Second); a.observeElastic(links, now) }
			tick()
			if _, ok := a.refillChoice(); ok {
				t.Fatal("created an extra slot")
			}
			a.slots[1].open--
			if i, ok := a.refillChoice(); !ok || i != 0 {
				t.Fatal("did not try the faster path at a natural completion")
			}
			a.slots[0] = tcpOccupancy{open: 5, bytes: tc.fast}
			a.slots[1].bytes = 8e6
			if _, ok := a.refillChoice(); ok {
				t.Fatal("repeated trial on a reserved slot")
			}
			for range refillWindows {
				tick()
			}
			a.slots[0].open--
			if i, ok := a.refillChoice(); !ok || i != tc.want {
				t.Fatalf("next link %d, ok=%v, want %d", i, ok, tc.want)
			}
			links[a.keys[0]].windowBlocked = true
			tick()
			if _, ok := a.refillChoice(); ok {
				t.Fatal("kept trial through client backpressure")
			}
		})
	}
}

func TestElasticRefillRequiresFreshTurnover(t *testing.T) {
	now := time.Now()
	for _, tc := range []string{"slow churn", "stale", "cooldown", "opt out", "busy primary", "high concurrency"} {
		t.Run(tc, func(t *testing.T) {
			a, _ := reversalFixture(now)
			a.state, a.allocations, a.slotSamples = "adapting", 32, 5
			a.elastic.ready = true
			a.elastic.samples[0].rate = 32e6
			a.elastic.samples[1].rate = 10e6
			a.slots[0] = tcpOccupancy{open: 4, bytes: 32e6}
			a.slots[1] = tcpOccupancy{open: 2, bytes: 10e6}
			switch tc {
			case "slow churn":
				a.allocations = 2
			case "stale":
				a.elastic.samples[1].last = now.Add(-time.Minute)
			case "cooldown":
				a.cooldownUntil = now.Add(time.Second)
			case "opt out":
				a.elastic.disableStartup = true
			case "busy primary":
				a.elastic.samples[0].peak = 12e6
			case "high concurrency":
				a.slots[0] = tcpOccupancy{open: 10, bytes: 80e6}
				a.elastic.samples[0].rate = 80e6
			}
			a.observeRefill(now, time.Second)
			if a.elastic.refill.total != 0 {
				t.Fatal("unsafe trial")
			}
		})
	}
}

func TestElasticSingleFlowRecovery(t *testing.T) {
	now := time.Now()
	a, links := reversalFixture(now)
	a.elastic.samples[0] = elasticSample{rate: 48e6, peak: 8e6, parallel: 6, last: now, windows: 6}
	a.elastic.samples[1].rate = 4e6
	a.slots[0] = tcpOccupancy{open: 6, bytes: 12e6}
	a.slots[1] = tcpOccupancy{open: 1, bytes: 8e6}
	a.observeElastic(links, now.Add(time.Second))
	if a.elastic.samples[0].rate == 12e6 {
		t.Fatal("followed a single window")
	}
	a.observeElastic(links, now.Add(2*time.Second))
	if a.elastic.samples[0].rate != 12e6 || a.elastic.samples[1].rate != 8e6 {
		t.Fatal("missed a sustained per-stream crossover", a.elastic.samples)
	}
}

func TestElasticRotatingShortBlocks(t *testing.T) {
	w := downloadWorkload{capacity: [2]float64{60, 10}, parallel: 6, chunkMB: 8, ticksPerSecond: 10, rotating: true}
	got := simulateAllocation(t, "elastic", w)
	single := simulateAllocation(t, "single", w)
	if got.bytes < .98*single.bytes || got.perLink[1] == 0 {
		t.Fatalf("6 streams: elastic %.2f MB/s vs single %.2f MB/s", got.bytes/150e6, single.bytes/150e6)
	}
}

func TestElasticRefillReversalCountsLiveStreams(t *testing.T) {
	for _, tc := range []struct {
		name string
		open int
		want bool
	}{
		{"same demand", 5, true},
		{"fewer transfers", 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			a, links := reversalFixture(now)
			a.elastic.refill = refillTrial{fast: 0, total: 6, fastRate: 32e6, peerRate: 10e6, windows: refillWindows, sum: refillWindows * 48e6}
			// Five open streams plus two completions in the previous window.
			a.elastic.samples[0] = elasticSample{rate: 40e6, peak: 8e6, parallel: 7, last: now, windows: 8}
			a.elastic.samples[1] = elasticSample{rate: 8e6, peak: 8e6, parallel: 1, last: now, windows: 8}
			a.slots[0] = tcpOccupancy{open: tc.open, bytes: 10e6}
			a.slots[1] = tcpOccupancy{open: 1, bytes: 8e6}
			a.observeElastic(links, now.Add(time.Second))
			a.observeElastic(links, now.Add(2*time.Second))
			if got := a.elastic.samples[0].rate == 10e6; got != tc.want {
				t.Fatalf("relearned=%v, want %v", got, tc.want)
			}
		})
	}
}
