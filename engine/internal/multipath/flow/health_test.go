package flow

import (
	"testing"
	"time"
)

func TestBusyAdaptiveStartsWithAllPaths(t *testing.T) {
	x := newTrace(3)
	for i := range 199 {
		x.advance(0, [4]int{18000, 17000})
		if x.a.mask != 0 {
			t.Fatalf("premature solo at %dms", 10*(i+1))
		}
	}
	x.advance(0, [4]int{18000, 17000})
	if x.a.mask == 0 {
		t.Fatal("long flow never calibrated")
	}
}
func TestAdaptiveWaitsForRampToSettle(t *testing.T) {
	x := newTrace(3)
	for second, perTick := range []int{5000, 14000, 26000, 38000, 38000, 38000} {
		for tick := range 100 {
			x.advance(0, [4]int{perTick, perTick})
			if x.a.mask != 0 && second*100+tick < 599 {
				t.Fatal("active calibration interrupted increasing joint rate", second, tick)
			}
		}
	}
	if x.a.mask == 0 {
		t.Fatal("plateau missed")
	}
	x = newTrace(3)
	for second := range 10 {
		for range 100 {
			x.advance(0, [4]int{5000 << second, 5000 << second})
		}
	}
	if x.a.mask == 0 {
		t.Fatal("growth deferred comparison without a bound")
	}
}

func TestAdaptiveUsesSecondQueueBeforeFirstFills(t *testing.T) {
	var a, b estimator
	a.start(80*time.Millisecond, 0)
	b.start(105*time.Millisecond, 0)
	a.assigned = 150 << 10
	plain, _ := a.cost(16384)
	queued, full := a.adaptiveCost(16384)
	idle, _ := b.adaptiveCost(16384)
	if full || plain >= idle || queued <= idle {
		t.Fatal(plain, idle, queued, full)
	}
}
func TestDegradationNeedsSustainedTraffic(t *testing.T) {
	var h pathHealth
	now := time.Unix(42, 0)
	var offset uint64
	advance := func(ms, base int, n uint64) bool {
		now = now.Add(time.Duration(ms) * time.Millisecond)
		offset += n
		return h.sustained(now, time.Duration(ms)*time.Millisecond, time.Duration(base)*time.Millisecond, offset)
	}
	for range 6 {
		if advance(500, 260, 32768) || advance(500, 50, 0) || advance(500, 50, 32768) || advance(40, 25, 32768) {
			t.Fatal("switched on stable RTT, idle or isolated spike")
		}
	}
	if advance(500, 50, 32768) || advance(500, 50, 32768) || !advance(500, 50, 32768) {
		t.Fatal("expected one review after sustained congestion")
	}
}
