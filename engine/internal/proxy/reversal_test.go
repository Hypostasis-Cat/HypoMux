package proxy

import (
	"testing"
	"time"
)

func reversalFixture(now time.Time) (*adaptiveAllocation, map[bindingKey]*linkPerformance) {
	a := &adaptiveAllocation{}
	a.reset([]Adapter{{Name: "a"}, {Name: "b"}}, now.Add(-time.Minute))
	a.elastic.updated = now
	a.elastic.samples = []elasticSample{
		{rate: 16e6, peak: 8e6, parallel: 2, last: now, windows: 6},
		{rate: 1e6, peak: 1e6, parallel: 1, last: now, windows: 6},
	}
	a.slots[0] = tcpOccupancy{open: 2, bytes: 1e6}
	a.slots[1] = tcpOccupancy{open: 1, bytes: 8e6}
	return a, map[bindingKey]*linkPerformance{a.keys[0]: {}, a.keys[1]: {}}
}

func TestElasticOnlyFollowsSustainedReversals(t *testing.T) {
	now := time.Now()
	a, links := reversalFixture(now)
	a.observeElastic(links, now.Add(time.Second))
	if a.elastic.samples[0].rate <= a.elastic.samples[1].rate {
		t.Fatal("followed a one-window spike")
	}
	a.observeElastic(links, now.Add(2*time.Second))
	if x, y := a.elastic.samples[0], a.elastic.samples[1]; x.rate != 1e6 || y.rate != 8e6 {
		t.Fatalf("did not relearn both rates: %v", a.elastic.samples)
	}
	for _, tc := range []struct {
		name   string
		change func(*adaptiveAllocation, map[bindingKey]*linkPerformance)
	}{
		{"same direction", func(a *adaptiveAllocation, _ map[bindingKey]*linkPerformance) { a.slots[1].bytes = 400000 }},
		{"client blocked", func(a *adaptiveAllocation, l map[bindingKey]*linkPerformance) { l[a.keys[1]].windowBlocked = true }},
		{"opt out", func(a *adaptiveAllocation, _ map[bindingKey]*linkPerformance) { a.elastic.disableStartup = true }},
		{"stale", func(a *adaptiveAllocation, _ map[bindingKey]*linkPerformance) {
			a.elastic.samples[0].last = now.Add(-time.Minute)
		}},
		{"guard", func(a *adaptiveAllocation, _ map[bindingKey]*linkPerformance) { a.cooldownUntil = now.Add(time.Minute) }},
		{"lower demand", func(a *adaptiveAllocation, _ map[bindingKey]*linkPerformance) { a.slots[0].open = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, links := reversalFixture(now)
			a.observeElastic(links, now.Add(time.Second))
			tc.change(a, links)
			a.observeElastic(links, now.Add(2*time.Second))
			if a.elastic.reversal[0] != 0 || a.elastic.samples[1].rate == 8e6 && a.elastic.samples[0].rate == 1e6 {
				t.Fatal("accepted unreliable evidence", a.elastic)
			}
		})
	}
}

func TestElasticVerifiedPreferenceRechecksOnce(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name    string
		peer    float64
		current uint64
		blocked bool
		want    int
	}{
		{"viable", 5e6, 5e6, false, 1},
		{"too slow", 400000, 5e6, false, 0},
		{"marginal gain", 4e6, 7e6, false, 0},
		{"backpressure", 5e6, 5e6, true, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, links := reversalFixture(now)
			b := &tcpBurst{started: now.Add(-time.Minute), primary: 0, verified: true, done: true, issued: 4,
				prior: [2]float64{8e6, 0}, reference: [2]float64{31.25e6, tc.peer}}
			a.burst = b
			a.elastic.samples[1] = elasticSample{}
			a.slots[1] = tcpOccupancy{}
			a.slots[0].bytes = tc.current
			for n := 1; n <= 3; n++ {
				links[a.keys[0]].windowBlocked = n == 3 && tc.blocked
				a.observeElastic(links, now.Add(time.Duration(n)*time.Second))
			}
			at := now.Add(3 * time.Second)
			if got := a.preferredStart(b, at); got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
			if tc.want == 1 && a.preferredStart(b, at) != 0 {
				t.Fatal("duplicate trial reservation")
			}
		})
	}
}

func TestElasticReversalUnderVerifiedPreference(t *testing.T) {
	w := downloadWorkload{capacity: [2]float64{30, 5}, reference: [2]int{250, 40}, parallel: 2, chunkMB: 64, rotating: true, swapAt: 70, ticksPerSecond: 10}
	r := simulateAllocation(t, "elastic", w)
	if got := r.bytes / 150e6; got < 13.5 {
		t.Fatalf("verified first choice captured later connections: %.2f MB/s", got)
	}
}
