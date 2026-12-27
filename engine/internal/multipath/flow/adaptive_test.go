package flow

import (
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// A simulated ordered-delivery trace. The controller never sees the link
// capacity or expected state. Only the optional source shaper is known.
type trace struct {
	a   adaptation
	s   deliverySample
	now time.Time
}

func newTrace(live uint8) *trace {
	x := &trace{now: time.Unix(1, 0), s: deliverySample{live: live, queued: true}}
	x.s.rtt = [wire.MaxPaths]time.Duration{25 * time.Millisecond, 15 * time.Millisecond, 30 * time.Millisecond, 21 * time.Millisecond}
	x.a.observe(x.now, x.s)
	return x
}

func (x *trace) advance(totalLimit int, speed [wire.MaxPaths]int) {
	mask := x.a.mask
	if mask == 0 {
		mask = x.s.live
	}
	total := 0
	for i, n := range speed {
		if mask&(1<<i) != 0 {
			total += n
		}
	}
	for i, n := range speed {
		if mask&(1<<i) == 0 {
			continue
		}
		if totalLimit > 0 && total > totalLimit {
			n = n * totalLimit / total
		}
		x.s.committed[i] += uint64(n)
		x.s.acked += uint64(n)
	}
	x.s.assigned = x.s.acked + 8192
	x.now = x.now.Add(10 * time.Millisecond)
	x.a.observe(x.now, x.s)
}

func TestAdaptiveDeliveryClasses(t *testing.T) {
	for _, tc := range []struct {
		label           string
		live            uint8
		cap             int
		nodeRate        int64
		queued          bool
		state, strategy string
		primary         int
	}{
		{"independent", 3, 0, 0, true, "independent", "multi", 0},
		{"unknown shared link", 3, 2000, 0, true, "shared", "primary", 2},
		{"node cap", 3, 1800, 180000, false, "shared", "primary", 2},
		{"app limited", 3, 1800, 0, false, "limited", "multi", 0},
		{"below provisioned cap", 3, 1200, 200000, false, "limited", "multi", 0},
		{"weak gain", 3, 2300, 0, true, "unknown", "multi", 0},
		{"four paths", 15, 0, 0, true, "independent", "multi", 0},
		{"noncontiguous slots", 13, 2000, 0, true, "shared", "primary", 4},
		{"one path", 4, 0, 0, true, "single", "single", 3},
	} {
		t.Run(tc.label, func(t *testing.T) {
			x := newTrace(tc.live)
			x.s.queued, x.s.nodeRate = tc.queued, tc.nodeRate
			for range 800 {
				x.advance(tc.cap, [4]int{2000, 2000, 2000, 2000})
				if x.a.result.Rounds < 2 && x.a.result.Strategy == "primary" {
					t.Fatal("latched on a single sample")
				}
			}
			r := x.a.result
			if r.State != tc.state || r.Primary != tc.primary || r.Strategy != tc.strategy {
				t.Fatalf("got %+v", r)
			}
			if tc.state == "limited" && (r.Rounds != 0 || x.a.mask != 0) {
				t.Fatal("limited demand triggered calibration", r)
			}
			if tc.state != "single" && tc.state != "limited" && (r.SingleMbps <= 0 || r.JointMbps <= 0 || r.Rounds != 2) {
				t.Fatal(r)
			}
		})
	}
}

func TestAdaptiveDesktopSharedWindow(t *testing.T) {
	// The desktop fixture paces the source at 1120 kbit/s, below either
	// path's 1280 kbit/s. A 500 ms window normally sees 17 chunks. Vary
	// one joint window, including the 14 chunks seen in CI.
	for _, tc := range []struct {
		name            string
		round, chunks   int
		state, strategy string
		primary         int
	}{
		{"stable cap", 2, 17, "shared", "primary", 1},
		{"first round below cap", 1, 14, "limited", "multi", 0},
		{"second round below cap", 2, 14, "limited", "multi", 0},
		{"conflicting rounds", 2, 19, "unknown", "multi", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newTrace(3)
			x.s.rtt = [4]time.Duration{16 * time.Millisecond, 22 * time.Millisecond}
			x.s.queued, x.s.nodeRate = false, 140000
			for tick := range 800 {
				chunks := 17
				if x.a.result.Rounds == tc.round-1 && x.a.mask == x.s.live {
					chunks = tc.chunks
				}
				// Spread cumulative ACKs over 50 ticks of 10 ms.
				if (tick+1)*chunks/50 != tick*chunks/50 {
					x.advance(4096, [4]int{4096, 4096})
				} else {
					x.advance(0, [4]int{})
				}
			}
			r := x.a.result
			if r.Rounds != tc.round || r.State != tc.state || r.Strategy != tc.strategy || r.Primary != tc.primary {
				t.Fatal(r)
			}
			if tc.primary != 0 && (x.s.committed[0] <= x.s.acked/2 || x.s.committed[1] == 0) {
				t.Fatalf("expected both paths to contribute and the preferred path to carry most bytes: %v", x.s.committed)
			}
			if tc.primary == 0 && x.a.mask != 0 {
				t.Fatal("inconclusive samples pinned a path")
			}
		})
	}
}

func TestAdaptiveAmbiguousPairBacksOff(t *testing.T) {
	for _, skew := range []bool{true, false} {
		x := newTrace(3)
		for range 1200 {
			speed := [4]int{2000, 2000}
			limit := 2000
			if skew {
				speed[1] = 850
			} else if x.a.result.Rounds%2 != 0 {
				limit = 2600
			}
			x.advance(limit, speed)
		}
		if r := x.a.result; r.Rounds != 2 || r.State != "unknown" || x.a.mask != 0 {
			t.Fatalf("skew=%v, expected a bounded comparison: %+v", skew, r)
		}
	}
}

func TestAdaptiveReleasesSlowPrimary(t *testing.T) {
	x := newTrace(3)
	for range 500 {
		x.advance(2000, [4]int{2000, 2000})
	}
	if x.a.mask != 2 {
		t.Fatal(x.a.result)
	}
	for range 210 {
		x.advance(0, [4]int{2000, 200})
	}
	if x.a.mask != 0 || x.a.result.Primary != 0 {
		t.Fatal("small continuous acknowledgements pinned a slow path")
	}
}

func TestAdaptiveRecheckStallAndChurn(t *testing.T) {
	speed := [4]int{2000, 2000}
	x := newTrace(3)
	for range 500 {
		x.advance(2000, speed)
	}
	if x.a.mask != 2 {
		t.Fatal("expected live preferred path", x.a)
	}
	for range 1700 {
		x.advance(0, speed)
	}
	if x.a.result.State != "independent" || x.a.mask != 0 {
		t.Fatal("did not resume multipath", x.a)
	}
	for range 2500 {
		x.advance(2000, speed)
	}
	if x.a.result.State != "shared" {
		t.Fatal("did not resume primary mode", x.a)
	}
	for range 45 {
		x.advance(0, [4]int{})
	}
	if x.a.mask != 0 || x.a.result.Rounds != 0 {
		t.Fatal("stalled choice persisted")
	}
	x.s.live = 1
	x.advance(0, speed)
	if x.a.result.Primary != 1 || x.a.result.State != "single" {
		t.Fatal(x.a)
	}
	x.s.live = 3
	x.advance(0, speed)
	if x.a.result.State != "unknown" || x.a.result.Primary != 0 {
		t.Fatal("reused old generation")
	}
}

func TestAdaptiveRepairsBypassSoloWindow(t *testing.T) {
	b := bridge{opts: Options{Selection: Adaptive}}
	if err := b.opts.defaults(); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		l := &link{Path: &carrier.Path{Index: i}}
		l.estimate.start(10*time.Millisecond, 0)
		b.paths[i] = l
	}
	b.adapt.mask = 1
	b.adapt.live = 3
	b.paths[0].busy = true
	if b.choose(-1, false) != nil {
		t.Fatal("solo measurement leaked to second path")
	}
	if b.choose(0, true) != b.paths[1] || b.choose(-1, true) != b.paths[1] {
		t.Fatal("repair blocked")
	}
	b.adapt.mask = 3
	b.paths[0].busy = false
	b.paths[1].service = 1e6
	b.adapt.jointStart[1] = 1e6
	b.paths[0].service = 100
	if b.choose(-1, false) != b.paths[1] {
		t.Fatal("old service biased the joint window")
	}
}

func TestAdaptiveLongFlowKeepsConfirmedGain(t *testing.T) {
	// 32 + 24 Mbit/s for five simulated minutes. Repeating the two
	// solo rounds every 18 s used to spend over 30 s on just one link.
	x := newTrace(3)
	speed := [4]int{40000, 30000}
	for range 800 {
		x.advance(0, speed)
	}
	if x.a.result.State != "independent" || x.a.result.Rounds != 2 {
		t.Fatal("missing initial comparison", x.a.result)
	}
	before := x.s.acked
	for i := range 30000 {
		x.advance(0, speed)
		if x.a.mask != 0 {
			t.Fatalf("stable traffic entered a solo window at tick %d", i)
		}
	}
	if x.a.result.Rounds != 2 || x.s.acked-before != 30000*(40000+30000) {
		t.Fatal("lost sustained joint delivery", x.a.result)
	}
	// A transient bad second must not force another comparison.
	for range 100 {
		x.advance(40000, speed)
	}
	for range 500 {
		x.advance(0, speed)
	}
	if x.a.result.Rounds != 2 || x.a.result.State != "independent" || x.a.mask != 0 {
		t.Fatal("short dip interrupted working paths", x.a.result)
	}
	// A sustained, previously unknown shared cap must still be detected.
	for range 900 {
		x.advance(30000, speed)
	}
	if x.a.result.State != "shared" || x.a.result.Strategy != "primary" || x.a.result.Rounds != 4 {
		t.Fatal("ignored a new shared bottleneck", x.a.result)
	}
}

func TestAdaptiveSevereSkewAndRecovery(t *testing.T) {
	for _, speed := range [][4]int{{100000, 2500}, {2500, 100000}} {
		x := newTrace(3)
		for range 4000 {
			x.advance(0, speed)
			if x.a.mask != 0 {
				t.Fatal("forced an asymmetric flow through a solo trial", speed, x.a.result)
			}
		}
		if x.a.result.State != "unknown" || x.a.result.Rounds != 0 {
			t.Fatal("inferred single-path capacity without measuring it", x.a.result)
		}
		for range 900 {
			x.advance(0, [4]int{100000, 100000})
		}
		if x.a.result.State != "independent" || x.a.result.Rounds != 2 || x.a.mask != 0 {
			t.Fatal("recovered path not compared", x.a.result)
		}
		// Collapse after a positive comparison. A historical joint gain
		// must not authorize a solo trial on the now severely degraded link.
		for range 3000 {
			x.advance(0, speed)
			if x.a.mask != 0 {
				t.Fatal("forced traffic onto a degraded path", x.a.result)
			}
		}
		if x.a.result.State != "unknown" || x.a.result.Strategy != "multi" {
			t.Fatal("kept old joint evidence after collapse", x.a.result)
		}
	}
}
