package proxy

import (
	"testing"
	"time"
)

func TestElasticThroughputMatrix(t *testing.T) {
	if testing.Short() {
		t.Skip("allocation sweep")
	}
	var losses, legacyLosses, originalLosses, wins, count, repeatedLosses, ratedLosses, reversedLosses int
	// Approximate subscriber rates in Mbps, separate from the simulated path.
	reference := map[float64]int{0.4: 4, 1: 10, 5: 40, 6: 50, 10: 80, 12: 100, 15: 125, 30: 250, 60: 500}
	for _, a := range []float64{12, 30, 60} {
		for _, b := range []float64{0.4, 1, 5, 10, a / 2, a} {
			for _, n := range []int{2, 4, 6, 8, 12, 16, 24, 32} {
				for _, mb := range []float64{8, 16, 64, 256} {
					w := downloadWorkload{capacity: [2]float64{a, b}, parallel: n, chunkMB: mb, rotating: true, ticksPerSecond: 10}
					single := simulateAllocation(t, "single", w).bytes
					old := simulateAllocation(t, "adaptive", w).bytes
					got := simulateAllocation(t, "elastic", w).bytes
					withRates := w
					withRates.reference = [2]int{reference[a], reference[b]}
					rated := simulateAllocation(t, "elastic", withRates).bytes
					if rated < single*.95 {
						ratedLosses++
					}
					if rated < old*.95 {
						t.Errorf("regression with estimated rates %+v", withRates)
					}
					withRates.reference = [2]int{reference[b], reference[a]}
					if simulateAllocation(t, "elastic", withRates).bytes < single*.95 {
						reversedLosses++
					}
					w.repeat, w.reuseRecent = true, true
					repeated := simulateAllocation(t, "elastic", w).bytes
					if repeated < single*.95 {
						repeatedLosses++
					}
					if repeated < old*.95 {
						t.Errorf("repeat lost over 5%% vs adaptive: %+v delivered %.3f", w, repeated/old)
					}
					count++
					if old < single*.95 {
						legacyLosses++
					}
					if got > single*1.05 {
						wins++
					}
					if got < old*.95 {
						t.Errorf("lost over 5%% vs adaptive: %+v delivered %.3f", w, got/old)
					}
					if got < single*.95 {
						losses++
						if n >= 16 {
							t.Errorf("starved high concurrency: %+v", w)
						}
						if a == 60 && (n == 4 || n == 8 || n == 16 || n == 32) {
							originalLosses++
						}
					}
				}
			}
		}
	}
	t.Logf("%d workloads, slower than single by >5%%: adaptive %d, elastic %d (original grid %d); elastic faster by >5%%: %d", count, legacyLosses, losses, originalLosses, wins)
	t.Logf("repeat after 6s idle with recent throughput enabled, slower than single by >5%%: %d", repeatedLosses)
	t.Logf("with local estimates: %d, inverted estimates: %d slower than single by >5%%", ratedLosses, reversedLosses)
	if losses > 24 || originalLosses > 12 || wins < 321 || repeatedLosses > 4 || ratedLosses > 1 || reversedLosses > 37 {
		t.Fatal("low-concurrency regression")
	}
}

func TestElasticRecentRequiresOptInAndFreshDualLinkEvidence(t *testing.T) {
	now := time.Now()
	pool := []Adapter{{Name: "a"}, {Name: "b"}}
	var a adaptiveAllocation
	prime := func() {
		a.reset(pool, now.Add(-time.Minute))
		a.elastic = elasticAllocation{reuseRecent: true, resuming: true, updated: now, lastDemand: now.Add(-6 * time.Second), samples: []elasticSample{
			{windows: 4, rate: 1e6, peak: 1e6, last: now.Add(-12 * time.Second)},
			{windows: 4, rate: 24e6, peak: 8e6, last: now.Add(-6 * time.Second)},
		}}
	}
	prime()
	if chosen, ok := a.elasticChoice(pool[0], pool, now); !ok || chosen.Name != "b" {
		t.Fatal("did not resume with the faster path")
	}
	for _, tc := range []struct {
		name   string
		change func()
	}{
		{"off", func() { a.elastic.reuseRecent = false }},
		{"stale", func() { a.elastic.lastDemand = now.Add(-61 * time.Second) }},
		{"missing", func() { a.elastic.samples[0].windows = 2 }},
		{"small gap", func() { a.elastic.samples[0].rate = 3e6 }},
		{"expired slow link", func() { a.elastic.samples[0].last = now.Add(-2 * time.Minute) }},
		{"slow sample clock", func() { a.elastic.updated = now.Add(-3 * time.Second) }},
		{"quota", func() { a.elastic.resumed = 4 }},
		{"guard", func() { a.cooldownUntil = now.Add(time.Minute) }},
		{"rebinding", func() { a.reset(pool, now) }},
	} {
		prime()
		tc.change()
		if _, ok := a.elasticChoice(pool[0], pool, now); ok {
			t.Error(tc.name)
		}
	}
	prime()
	links := map[bindingKey]*linkPerformance{a.keys[0]: {}, a.keys[1]: {}}
	a.slots[1].open = 2
	a.slots[1].bytes = 400000
	a.observeElastic(links, now.Add(time.Second))
	if a.elastic.resuming || a.elastic.samples[1].windows != 1 || a.elastic.samples[1].peak > 200000 {
		t.Fatal("trusted old path after a collapse")
	}
	prime()
	links[a.keys[0]].windowBlocked = true
	a.observeElastic(links, now.Add(time.Second))
	if a.elastic.resuming {
		t.Fatal("retained blocked path")
	}
}

func TestElasticDefaultDoesNotReuseOnSwappedPaths(t *testing.T) {
	w := downloadWorkload{capacity: [2]float64{60, 0.4}, parallel: 4, chunkMB: 256, rotating: true, ticksPerSecond: 10}
	cold := simulateAllocation(t, "elastic", w)
	w.repeat, w.swapBetween = true, true
	if swapped := simulateAllocation(t, "elastic", w); swapped.bytes < cold.bytes*.95 {
		t.Fatalf("carried old path across downloads: %.1f", swapped.bytes/cold.bytes)
	}
}

func TestElasticReservationsAndBackpressure(t *testing.T) {
	now := time.Now()
	pool := []Adapter{{Name: "a"}, {Name: "b"}, {Name: "c"}}
	p := newPerformanceTable()
	p.now = func() time.Time { return now }
	s := newScheduler(pool, false)
	s.performance = p
	s.setStrategy(StrategyElastic)
	p.allocation.reset(pool, now)
	for _, a := range pool {
		p.link(a)
	}
	for range 6 {
		now = now.Add(time.Second)
		for i, rate := range []uint64{8 << 20, 1 << 20, 3 << 20} {
			p.allocation.slots[i].open = 1
			p.allocation.slots[i].bytes = rate
		}
		p.allocation.observe(p.links, now, false)
	}
	chosen, lease, ok := s.acquireTCP(nil, "")
	if !ok || chosen.Name != "a" {
		t.Fatal("did not prefer fast link", chosen)
	}
	lease.finish()
	if x := s.performanceSnapshot(); x.State != "elastic-refill" || x.Links[0].AllocationShare != 0 || x.Links[0].ActiveDownloads != 1 {
		t.Fatalf("unexpected snapshot: %+v", x)
	}
	chosen, lease, ok = s.acquireTCP(map[string]struct{}{"a": {}}, "")
	if !ok || chosen.Name == "a" || lease.slot != nil {
		t.Fatal("ignored filter or leaked reservation")
	}
	lease.finish()
	p.link(pool[0]).windowBlocked = true
	p.allocation.observe(p.links, now.Add(time.Second), false)
	if _, ok := p.allocation.elasticChoice(pool[1], pool, now.Add(time.Second)); ok {
		t.Fatal("client backpressure trained elastic policy")
	}
	if p.allocation.elastic.samples[0].windows != 0 {
		t.Fatal("retained blocked evidence")
	}
}

func TestElasticReversalAndStaleEvidence(t *testing.T) {
	w := downloadWorkload{capacity: [2]float64{60, 10}, parallel: 16, chunkMB: 32, rotating: true, swapAt: 70, ticksPerSecond: 10}
	if simulateAllocation(t, "elastic", w).bytes < simulateAllocation(t, "rr", w).bytes*.99 {
		t.Fatal("did not adapt to reversal")
	}
	now := time.Now()
	pool := []Adapter{{Name: "a"}, {Name: "b"}}
	var a adaptiveAllocation
	a.reset(pool, now)
	a.elastic = elasticAllocation{ready: true, warm: true, updated: now, samples: []elasticSample{{rate: 80, last: now}, {rate: 5, last: now.Add(-6 * time.Minute)}}}
	if chosen, ok := a.elasticChoice(pool[0], pool, now); !ok || chosen.Name != "b" {
		t.Fatal("did not retry idle link")
	}
	a.slots[1].open = 1
	if chosen, _ := a.elasticChoice(pool[0], pool, now); chosen.Name != "a" {
		t.Fatal("duplicated trial")
	}
	if _, ok := a.elasticChoice(pool[0], pool, now.Add(5*time.Second)); ok {
		t.Fatal("used stale evidence")
	}
	a.cooldownUntil = now.Add(30 * time.Second)
	if _, ok := a.elasticChoice(pool[0], pool, now); ok {
		t.Fatal("ignored throughput guard")
	}
}
