package proxy

import (
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"
)

func TestAdaptiveConstrainedDialsPreservePoolLearning(t *testing.T) {
	now := time.Now()
	pool := []Adapter{
		{Name: "dual-a", SourceIP: "127.0.0.1", SourceIPv6: "2001:db8::1", Weight: 1},
		{Name: "dual-b", SourceIP: "127.0.0.2", SourceIPv6: "2001:db8::2", Weight: 1},
		{Name: "ipv4-only", SourceIP: "127.0.0.3", Weight: 1},
	}
	p := newPerformanceTable()
	p.now = func() time.Time { return now }
	s := newScheduler(pool, false)
	s.strategy, s.performance = StrategyAdaptive, p
	// The first dial may itself be IPv6-constrained. Learning still belongs
	// to the configured pool, not whichever address family arrived first.
	_, lease, ok := s.acquireTCP(map[string]struct{}{"ipv4-only": {}}, "")
	if !ok {
		t.Fatal("missing constrained candidate")
	}
	lease.finish()
	if !p.allocation.matches(pool) {
		t.Fatal("initialized learning from a filtered subset")
	}
	p.allocation.state = "adapting"
	p.allocation.shares = []float64{0.5, 0.3, 0.2}
	p.allocation.started = now.Add(-time.Minute)
	started := p.allocation.started
	counts := map[string]int{}
	for range 100 {
		for _, excluded := range []map[string]struct{}{{"ipv4-only": {}}, {"dual-a": {}}, nil} {
			a, lease, ok := s.acquireTCP(excluded, "")
			if !ok {
				t.Fatal("missing candidate")
			}
			lease.finish()
			if _, blocked := excluded[a.Name]; blocked {
				t.Fatal("selected excluded adapter", a.Name)
			}
			if excluded == nil {
				counts[a.Name]++
			}
			now = now.Add(time.Millisecond)
		}
	}
	if p.allocation.state != "adapting" || p.allocation.started != started || !reflect.DeepEqual(p.allocation.shares, []float64{0.5, 0.3, 0.2}) {
		t.Fatal("constrained dial erased pool learning", p.allocation)
	}
	if !reflect.DeepEqual(counts, map[string]int{"dual-a": 50, "dual-b": 30, "ipv4-only": 20}) || p.allocation.allocations != 100 {
		t.Fatal("constrained dials distorted full-pool allocation", counts, p.allocation.allocations)
	}
	s.update(SchedulingConfig{Strategy: StrategyAdaptive, Adapters: pool[:2]})
	_, lease, _ = s.acquireTCP(nil, "")
	lease.finish()
	if !p.allocation.matches(pool[:2]) || p.allocation.state != "warming-up" {
		t.Fatal("real pool change did not reset learning", p.allocation)
	}
}

func TestAdaptiveMultiLinkFloorAndLegacyIsolation(t *testing.T) {
	p, _, now := adaptiveFixture()
	var adapters []Adapter
	for i := 0; i < 8; i++ {
		a := Adapter{Name: fmt.Sprint(i), SourceIP: fmt.Sprintf("127.0.0.%d", i+1), Weight: i + 1}
		adapters = append(adapters, a)
		l := p.link(a)
		l.rate = 1
		l.windowRate = 1
		l.windowTransfers = 2
		if i == 0 {
			l.rate = 1000
			l.windowRate = 1000
		}
	}
	p.allocation.reset(adapters, *now)
	for range 100 {
		*now = now.Add(time.Second)
		p.allocation.allocations += 32
		p.allocation.observe(p.links, *now, false)
	}
	counts := make(map[string]int)
	for range 8000 {
		counts[p.allocation.choose(adapters, adapters[0]).Name]++
	}
	for _, a := range adapters {
		if counts[a.Name] < 499 {
			t.Fatal("starved candidate", a.Name, counts)
		}
	}
	for _, weighted := range []bool{false, true} {
		withModel := newScheduler(adapters, weighted)
		withModel.performance = p
		baseline := newScheduler(adapters, weighted)
		for i := 0; i < 100; i++ {
			want, _ := baseline.Select(nil)
			got, l, _ := withModel.acquireTCP(nil, "")
			if got.Name != want.Name {
				t.Fatal("changed legacy selection", weighted, i)
			}
			l.finish()
		}
	}
}

func TestAdaptiveSharesBoundedAndGuarded(t *testing.T) {
	p, adapters, now := adaptiveFixture()
	p.allocation.reset(adapters, *now)
	for i, a := range adapters {
		l := p.link(a)
		l.windowTransfers = 4
		l.windowRate = 100 / float64(1+19*i)
		l.rate = l.windowRate
	}
	for second := 1; second <= 60; second++ {
		*now = now.Add(time.Second)
		for range 8 {
			p.allocation.choose(adapters, adapters[second%2])
		}
		before := p.allocation.shares[0]
		p.allocation.observe(p.links, *now, false)
		if math.Abs(p.allocation.shares[0]-before) > 0.050001 {
			t.Fatal("abrupt allocation change")
		}
	}
	if p.allocation.state != "adapting" || p.allocation.shares[0] <= 0.6 {
		t.Fatal("never adapted", p.allocation)
	}
	counts := map[string]int{}
	for range 400 {
		counts[p.allocation.choose(adapters, adapters[0]).Name]++
	}
	if counts["slow"] < 100 || counts["fast"] <= 200 {
		t.Fatal("share floor or adaptation failed", counts)
	}
	// Even a gradual capacity loss must trip the aggregate throughput guard.
	for _, l := range p.links {
		l.windowRate *= 0.5
		l.rate *= 0.5
	}
	for range 5 {
		*now = now.Add(time.Second)
		p.allocation.observe(p.links, *now, false)
	}
	if p.allocation.state != "throughput-guard" || p.allocation.shares[0] != 0.5 {
		t.Fatal("missing throughput guard", p.allocation)
	}
	for range 20 {
		*now = now.Add(time.Second)
		p.allocation.allocations += 8
		p.allocation.observe(p.links, *now, false)
	}
	if p.allocation.state != "throughput-guard" {
		t.Fatal("guard did not hold cooldown")
	}
}

func TestAdaptiveRequiresDemandAndConnectionTurnover(t *testing.T) {
	p, adapters, now := adaptiveFixture()
	p.allocation.reset(adapters, *now)
	for i, a := range adapters {
		l := p.link(a)
		l.windowTransfers = 2
		l.windowRate = 100 / float64(i+1)
		l.rate = l.windowRate
	}
	for range 40 {
		*now = now.Add(time.Second)
		p.allocation.observe(p.links, *now, false)
	}
	if p.allocation.state == "adapting" {
		t.Fatal("adapted without natural arrivals")
	}
	p.link(adapters[1]).windowBlocked = true
	p.allocation.allocations = 100
	p.allocation.observe(p.links, *now, false)
	if p.allocation.state != "insufficient-demand" || p.allocation.reference != 0 {
		t.Fatal("learned from blocked client")
	}
}

func TestAdaptiveTCPReplenishesActiveTransfers(t *testing.T) {
	p, pool, now := adaptiveFixture()
	s := newScheduler(pool, false)
	s.performance = p
	s.setStrategy(StrategyAdaptive)
	var active []*performanceLease
	for i := range 12 {
		var excluded map[string]struct{}
		if i >= 8 {
			excluded = map[string]struct{}{pool[0].Name: {}}
		}
		_, l, _ := s.acquireTCP(excluded, "")
		l.attach()
		defer l.finish()
		active = append(active, l)
	}
	sample := func() {
		for _, l := range active {
			if !l.finished {
				l.bytes.Add(128 * 1024)
				l.link.bytes.Add(128 * 1024)
			}
		}
		*now = now.Add(time.Second)
		p.sample()
	}
	for range 5 {
		sample()
	}
	if p.allocation.slots[0].open != 4 || p.allocation.slots[1].open != 4 || s.performanceSnapshot().EffectiveTCPStrategy != StrategyAdaptive {
		t.Fatal("constrained connections counted as available slots", p.allocation)
	}
	// Two downloads complete on the first link. Both replacements should
	// return there. A third dial must see the reservations even before attach.
	active[0].finish()
	active[2].finish()
	for _, want := range []string{"fast", "fast", "fast", "slow"} {
		got, l, _ := s.acquireTCP(nil, "")
		defer l.finish()
		if got.Name != want {
			t.Fatalf("reserved %s, want %s (slots %v)", got.Name, want, p.allocation.slots)
		}
	}
	sample()
	if p.allocation.slots[0].open != 2 || p.allocation.slots[1].open != 4 {
		t.Fatal("pending dials counted as downloads", p.allocation.slots)
	}
	active[4].finish()
	sample()
	if p.allocation.slotSamples != 0 || s.performanceSnapshot().EffectiveTCPStrategy != StrategyRoundRobin {
		t.Fatal("continued balancing after demand disappeared")
	}
}

func TestAdaptivePendingDialCannotOccupyNewPool(t *testing.T) {
	p, pool, now := adaptiveFixture()
	s := newScheduler(pool, false)
	s.performance = p
	s.setStrategy(StrategyAdaptive)
	_, old, _ := s.acquireTCP(nil, "")
	defer old.finish()
	pool[1].SourceIP = "127.0.0.3"
	s.update(SchedulingConfig{Strategy: StrategyAdaptive, Adapters: pool})
	_, current, _ := s.acquireTCP(nil, "")
	defer current.finish()
	*now = now.Add(time.Second)
	old.attach()
	current.attach()
	for _, l := range []*performanceLease{old, current} {
		l.bytes.Add(128 * 1024)
		l.link.bytes.Add(128 * 1024)
	}
	p.sample()
	if p.allocation.slots[0].open != 1 || old.slot == current.slot {
		t.Fatal("old dial affected the new pool", p.allocation.slots)
	}
	old.finish()
	if p.allocation.slots[0].open != 1 {
		t.Fatal("old release affected the new pool")
	}
}

func TestSteamReplacementKeepsOneAdaptiveSlot(t *testing.T) {
	p, pool, _ := adaptiveFixture()
	adapter, old := p.acquire(pool, true, pool[0])
	old.attach()
	_, next := p.acquire([]Adapter{adapter}, false, adapter)
	next.attachReplacing(old)
	old.finish()
	if p.allocation.slots[0].open != 1 || next.slot == nil || old.slot != nil || p.allocation.allocations != 1 {
		t.Fatal("CDN replacement lost or duplicated the reservation")
	}
	next.finish()
	if p.allocation.slots[0].open != 0 {
		t.Fatal("CDN replacement leaked its reservation")
	}
}

func TestAdaptiveTCPReplenishmentTiesAndBackpressure(t *testing.T) {
	p, pool, now := adaptiveFixture()
	a := &p.allocation
	a.reset(pool, *now)
	for i, adapter := range pool {
		l := p.link(adapter)
		l.windowRate = 256 * 1024
		// The second link is crowded, with less than 64 KiB per stream.
		l.windowTransfers = 2
		a.slots[i] = tcpOccupancy{open: 2, bytes: 256 * 1024}
	}
	a.observe(p.links, *now, false)
	for _, fallback := range pool {
		if got := a.choose(pool, fallback); got.Name != fallback.Name {
			t.Fatal("tie did not respect the rotation")
		}
	}
	p.link(pool[1]).windowTransfers = 0
	for i := range a.slots {
		a.slots[i].bytes = 256 * 1024
	}
	a.slots[1].open = 8
	a.observe(p.links, *now, false)
	if a.state != "insufficient-demand" || a.shares[0] != 0.5 || a.choose(pool, pool[1]).Name != pool[0].Name {
		t.Fatal("slow streams should permit equal replenishment without rate learning")
	}
	p.link(pool[1]).windowBlocked = true
	for i := range a.slots {
		a.slots[i].bytes = 256 * 1024
	}
	a.observe(p.links, *now, false)
	if a.balancingTCP() || a.choose(pool, pool[1]).Name != pool[1].Name {
		t.Fatal("client backpressure should restore legacy selection")
	}
}

// The environment below determines delivered bytes independently of scheduler
// predictions: two rate-limited links, per-stream source limits and an optional
// startup bottleneck. No Internet or WeGame-specific assumptions are required.
type allocationSimulationResult struct {
	bytes    float64
	perLink  [2]float64
	adapting int
}

type downloadWorkload struct {
	reference                        [2]int // optional locally configured downlink rates in Mbps
	countStartup, disableStartup     bool
	repeat, reuseRecent, swapBetween bool
	name                             string
	capacity                         [2]float64
	startup, rotating                bool
	swapAt                           int
	parallel                         int
	chunkMB                          float64
	ticksPerSecond                   int
}

func simulateAllocation(t *testing.T, strategy string, workload downloadWorkload) allocationSimulationResult {
	t.Helper()
	p, adapters, now := adaptiveFixture()
	p.reuseRecent = workload.reuseRecent
	p.disableStartup = workload.disableStartup
	secondName := adapters[1].Name
	if strategy == "single" {
		if workload.capacity[1] > workload.capacity[0] {
			adapters = adapters[1:]
		} else {
			adapters = adapters[:1]
		}
	}
	if workload.parallel == 0 {
		workload.parallel = 16
	}
	if workload.chunkMB == 0 {
		workload.chunkMB = 64
	}
	s := newScheduler(adapters, false)
	if workload.reference != [2]int{} && len(adapters) == 2 {
		s.links = map[string]*policyLink{}
		for i, x := range adapters {
			s.links[x.Name] = &policyLink{rule: LinkRule{Role: "always", ReferenceMbps: workload.reference[i]}}
		}
	}
	s.performance = p
	if strategy == "adaptive" {
		s.setStrategy(StrategyAdaptive)
	} else if strategy == "elastic" {
		s.setStrategy(StrategyElastic)
	}
	type stream struct {
		lease     *performanceLease
		link      int
		remaining float64
	}
	var streams []*stream
	oldSelected := map[string]time.Time{}
	result := allocationSimulationResult{}
	arrival := tcpArrival{endpoint: "download.test:443"}
	var nextCheck time.Time
	spawn := func() bool {
		var chosen Adapter
		var lease *performanceLease
		if strategy == "old" {
			// Old rate/load heuristic, without periodic exploration. The startup
			// regression uses only 16 selections, before the first exploration.
			fallback, _ := s.Select(nil)
			chosen = fallback
			fresh := true
			for _, a := range adapters {
				l := p.link(a)
				if l.samples < 3 || now.Sub(l.updated) > 30*time.Second {
					fresh = false
				}
			}
			best := -1.0
			minLoad := int(^uint(0) >> 1)
			oldest := now.Add(time.Second)
			for _, a := range adapters {
				l := p.link(a)
				if fresh {
					score := l.rate / float64(l.load+1)
					if score > best*1.1 || score >= best/1.1 && oldSelected[a.Name].Before(oldest) {
						best = score
						chosen = a
						oldest = oldSelected[a.Name]
					}
				} else if l.load < minLoad || l.load == minLoad && oldSelected[a.Name].Before(oldest) {
					minLoad = l.load
					chosen = a
					oldest = oldSelected[a.Name]
				}
			}
			_, lease = p.acquire(adapters, false, chosen)
			oldSelected[chosen.Name] = *now
		} else {
			if strategy == "elastic" {
				if now.Before(nextCheck) {
					return false
				}
				var ok bool
				chosen, lease, ok = s.tcpAttempt(&arrival, nil, "download.test", "download.test")
				if !ok {
					if arrival.wait > 0 {
						nextCheck = now.Add(arrival.wait)
						return false
					}
					t.Fatal("eligible pair lost all routes")
				}
				arrival = tcpArrival{endpoint: "download.test:443"}
			} else {
				chosen, lease, _ = s.acquireTCP(nil, "")
			}
		}
		lease.attach()
		idx := 0
		if chosen.Name == secondName {
			idx = 1
		}
		streams = append(streams, &stream{lease: lease, link: idx, remaining: workload.chunkMB})
		return true
	}
	ticks := max(1, workload.ticksPerSecond)
	duration := 180 * ticks
	total := duration
	if workload.repeat {
		total *= 2
	}
	for tick := range total {
		// Reuse the same scheduler after a short idle gap. Only the second
		// download contributes to the reported result.
		if tick == duration {
			for _, f := range streams {
				f.lease.finish()
			}
			streams = nil
			for range 6 {
				*now = now.Add(time.Second)
				p.sample()
			}
			result = allocationSimulationResult{}
			if workload.swapBetween {
				workload.capacity[0], workload.capacity[1] = workload.capacity[1], workload.capacity[0]
			}
		}
		second := (tick % duration) / ticks
		desired := min(4, workload.parallel)
		if second >= 6 {
			desired = workload.parallel
		}
		for len(streams) < desired {
			if !spawn() {
				break
			}
		}
		counts := [2]int{}
		for _, f := range streams {
			counts[f.link]++
		}
		limits := workload.capacity
		if workload.swapAt > 0 && second >= workload.swapAt {
			limits[0], limits[1] = limits[1], limits[0]
		}
		if workload.startup && second < 15 {
			limits[1] = 2
		}
		for _, f := range streams {
			delivered := math.Min(8, limits[f.link]/float64(counts[f.link])) / float64(ticks)
			if workload.rotating {
				delivered = math.Min(delivered, f.remaining)
				f.remaining -= delivered
			}
			amount := uint64(delivered * 1000000)
			f.lease.bytes.Add(amount)
			f.lease.link.bytes.Add(amount)
			if second >= 30 || workload.countStartup {
				result.bytes += float64(amount)
				result.perLink[f.link] += float64(amount)
			}
		}
		*now = now.Add(time.Second / time.Duration(ticks))
		if (tick+1)%ticks == 0 {
			p.sample()
			if p.allocation.state == "adapting" {
				result.adapting++
			}
		}
		if workload.rotating {
			alive := streams[:0]
			for _, f := range streams {
				if f.remaining <= 0 {
					f.lease.finish()
				} else {
					alive = append(alive, f)
				}
			}
			streams = alive
		}
	}
	for _, f := range streams {
		f.lease.finish()
	}
	return result
}

func TestAdaptiveDownloadModelAgainstRoundRobin(t *testing.T) {
	for _, tc := range []downloadWorkload{
		{name: "startup-long-streams", capacity: [2]float64{35, 35}, startup: true},
		{name: "symmetric-chunks", capacity: [2]float64{35, 35}, rotating: true},
		{name: "asymmetric-chunks", capacity: [2]float64{60, 10}, rotating: true},
		{name: "reversed-chunks", capacity: [2]float64{10, 60}, rotating: true},
		{name: "capacity-swap", capacity: [2]float64{60, 10}, rotating: true, swapAt: 70},
		{name: "smaller-chunks", capacity: [2]float64{60, 10}, rotating: true, chunkMB: 16},
		{name: "fewer-connections", capacity: [2]float64{60, 10}, rotating: true, parallel: 8},
		{name: "more-connections", capacity: [2]float64{80, 10}, rotating: true, parallel: 32},
		{name: "very-slow-secondary", capacity: [2]float64{50, 1}, rotating: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := simulateAllocation(t, "rr", tc)
			adaptive := simulateAllocation(t, "adaptive", tc)
			old := simulateAllocation(t, "old", tc)
			single := simulateAllocation(t, "single", tc)
			t.Logf("delivered MB: single=%.2f round-robin=%.2f old=%.2f adaptive=%.2f; adaptive link MB=%v, adapting seconds=%d", single.bytes/1e6, rr.bytes/1e6, old.bytes/1e6, adaptive.bytes/1e6, [2]float64{adaptive.perLink[0] / 1e6, adaptive.perLink[1] / 1e6}, adaptive.adapting)
			if adaptive.bytes < rr.bytes*0.98 {
				t.Fatal("regressed against round-robin in controlled workload")
			}
			if tc.startup && old.bytes >= rr.bytes*0.9 {
				t.Fatal("model did not reproduce old allocation regression")
			}
			if tc.name == "asymmetric-chunks" || tc.name == "reversed-chunks" || tc.name == "more-connections" {
				if adaptive.bytes < single.bytes*1.05 {
					t.Fatal("insufficient gain over the fast link alone")
				}
			}
			if tc.rotating && tc.capacity[0] != tc.capacity[1] && tc.swapAt == 0 {
				if adaptive.adapting == 0 || adaptive.bytes < rr.bytes*1.2 {
					t.Fatal("fast link still starved as slower chunks accumulated")
				}
			}
		})
	}
}

// A grid, not a distribution of users. Refill every 100 ms while the
// performance sampler runs at its normal one-second interval.
func TestAdaptiveDownloadSweep(t *testing.T) {
	var wins, losses, cases int
	for _, secondary := range []float64{0.4, 1, 5, 10, 30, 60} {
		for _, parallel := range []int{4, 8, 16, 32} {
			for _, chunk := range []float64{8, 16, 64, 256} {
				w := downloadWorkload{capacity: [2]float64{60, secondary}, parallel: parallel, chunkMB: chunk, rotating: true, ticksPerSecond: 10}
				single := simulateAllocation(t, "single", w)
				adaptive := simulateAllocation(t, "adaptive", w)
				gain := adaptive.bytes / single.bytes
				t.Logf("secondary=%.1f parallel=%d chunk=%.0f relative=%.4f", secondary, parallel, chunk, gain)
				cases++
				if gain > 1.05 {
					wins++
				} else if gain < 0.95 {
					losses++
					if parallel >= 16 {
						t.Errorf("fast link starved despite ample concurrency: %+v, gain %.4f", w, gain)
					}
				}
			}
		}
	}
	t.Logf("versus single: %d faster, %d within 5%%, %d slower (%d workloads)", wins, cases-wins-losses, losses, cases)
}
