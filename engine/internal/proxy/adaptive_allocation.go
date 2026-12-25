package proxy

import (
	"math"
	"time"
)

// Each link retains at least half its uniform share. For sustained concurrent
// TCP downloads this is a target for active transfers, otherwise new arrivals.
// All state is protected by performanceTable.mu.
type adaptiveAllocation struct {
	responses     map[uint64]*responseHistory
	burst         *tcpBurst
	elastic       elasticAllocation
	keys          []bindingKey
	shares        []float64
	credit        []float64
	slots         []tcpOccupancy
	slotSamples   int
	started       time.Time
	cooldownUntil time.Time
	state         string
	allocations   int
	priorArrivals int
	windowSamples int
	windowTotal   float64
	reference     float64
}

func (a *adaptiveAllocation) reset(candidates []Adapter, now time.Time) {
	n := len(candidates)
	*a = adaptiveAllocation{
		started: now, state: "warming-up", keys: make([]bindingKey, n),
		shares: make([]float64, n), credit: make([]float64, n), slots: make([]tcpOccupancy, n),
	}
	for i, candidate := range candidates {
		a.keys[i] = performanceKey(candidate)
		a.shares[i] = 1 / float64(n)
	}
}
func (a *adaptiveAllocation) matches(candidates []Adapter) bool {
	if len(candidates) != len(a.keys) {
		return false
	}
	for i, candidate := range candidates {
		if a.keys[i] != performanceKey(candidate) {
			return false
		}
	}
	return true
}
func (a *adaptiveAllocation) uniform(state string) {
	for i := range a.shares {
		a.shares[i] = 1 / float64(len(a.shares))
		a.credit[i] = 0
	}
	a.priorArrivals = 0
	a.state = state
}

type tcpOccupancy struct {
	open      int
	completed int
	bytes     uint64
	responses *responseBytes
}

func (a *adaptiveAllocation) slotFor(name string) *tcpOccupancy {
	for i, key := range a.keys {
		if key.name == name {
			return &a.slots[i]
		}
	}
	return nil
}

func (a *adaptiveAllocation) balancingTCP() bool {
	return a.slotSamples > 0
}

// Even before learning rates, avoid piling new chunks onto an already busy
// slow link. Several small transfers can together provide enough evidence
// for equal replenishment without qualifying for a share increase.
func (a *adaptiveAllocation) sampleOccupancy(links map[bindingKey]*linkPerformance) {
	busy := true
	for i, key := range a.keys {
		slot := &a.slots[i]
		l := links[key]
		if l == nil || l.windowBlocked || slot.open+slot.completed < 2 || slot.bytes < 128*1024 {
			busy = false
		}
		slot.bytes, slot.completed = 0, 0
		if slot.responses != nil {
			slot.responses.advance(l)
		}
	}
	if busy {
		a.slotSamples = min(5, a.slotSamples+1)
	} else {
		a.slotSamples = 0
		a.priorArrivals = 0
	}
}

// Called only for the validated, unfiltered pool.
func (a *adaptiveAllocation) choose(candidates []Adapter, fallback Adapter) Adapter {
	a.allocations++
	if a.balancingTCP() {
		// Count open chunks instead of arrivals: slow transfers occupy slots
		// for longer. Replenish the largest deficit, never move a live flow.
		total := 1
		for _, slot := range a.slots {
			total += slot.open
		}
		best, deficit := 0, math.Inf(-1)
		for i, share := range a.shares {
			missing := share*float64(total) - float64(a.slots[i].open)
			if missing > deficit || (missing == deficit && candidates[i].Name == fallback.Name) {
				best, deficit = i, missing
			}
		}
		return candidates[best]
	}
	if a.state != "adapting" {
		return fallback
	}
	// Smooth weighted rotation distributes a bounded share rather than letting
	// every concurrent dial chase the largest instantaneous score.
	best := 0
	for i, share := range a.shares {
		a.credit[i] += share
		if a.credit[i] > a.credit[best] {
			best = i
		}
	}
	a.credit[best]--
	return candidates[best]
}

func (a *adaptiveAllocation) observe(links map[bindingKey]*linkPerformance, now time.Time, udp bool) {
	if len(a.keys) < 2 {
		return
	}
	var total float64
	minimumTransfers := 2
	if udp {
		minimumTransfers = 1
	} else {
		a.observeElastic(links, now)
		a.sampleOccupancy(links)
	}
	for _, key := range a.keys {
		l := links[key]
		// TCP needs multiple streams; UDP permits a multiplexed QUIC flow.
		// Startup, idle keep-alives and cumulative historical samples don't qualify.
		if l == nil || l.windowTransfers < minimumTransfers || l.windowBlocked || l.windowRate <= 0 {
			a.windowSamples, a.windowTotal, a.allocations = 0, 0, 0
			a.reference = 0
			if now.Before(a.cooldownUntil) {
				a.uniform("throughput-guard")
			} else {
				a.uniform("insufficient-demand")
			}
			return
		}
		total += l.windowRate
	}
	if now.Before(a.cooldownUntil) {
		a.uniform("throughput-guard")
		a.allocations = 0
		return
	}
	a.windowTotal += total
	a.windowSamples++
	if a.windowSamples < 5 {
		return
	}
	mean := a.windowTotal / float64(a.windowSamples)
	arrivals := a.allocations
	a.windowSamples, a.windowTotal, a.allocations = 0, 0, 0
	if now.Sub(a.started) < 15*time.Second {
		a.uniform("warming-up")
		a.reference = mean
		return
	}
	// Large chunks may turn over across two windows. Count those arrivals
	// once, only under continuous demand and with fresh arrivals this window.
	if arrivals == 0 || arrivals+a.priorArrivals < max(4, len(a.keys)) {
		if a.slotSamples >= 5 {
			a.priorArrivals = arrivals
		}
		return
	}
	a.priorArrivals = 0
	// During TCP warm-up fast chunks can finish ahead of slow ones. A drop
	// under round-robin is not evidence against a change we haven't made.
	// Use the last unadjusted window as the baseline for the first trial.
	if !udp && a.state != "adapting" {
		a.reference = mean
	}
	if a.reference > 0 && mean < a.reference*0.9 {
		a.uniform("throughput-guard")
		a.cooldownUntil = now.Add(30 * time.Second)
		a.reference = 0
		return
	}
	if a.reference == 0 {
		a.reference = mean
	} else {
		a.reference += 0.2 * (mean - a.reference)
	}
	var observed float64
	slowest := math.Inf(1)
	for _, key := range a.keys {
		rate := links[key].rate
		observed += rate
		slowest = min(slowest, rate)
	}
	if observed <= 0 {
		return
	}
	// With sustained slots we can follow measured service more closely.
	// Shrink every deviation from uniform by the same factor until even
	// the slowest link has at least half of its equal share.
	equal, weight := 1/float64(len(a.keys)), 0.5
	if a.slotSamples >= 5 {
		weight = 1
		if lowest := slowest / observed; lowest < equal/2 {
			weight = (equal / 2) / (equal - lowest)
		}
	}
	target := make([]float64, len(a.keys))
	maxChange := 0.0
	for i, key := range a.keys {
		target[i] = (1-weight)*equal + weight*links[key].rate/observed
		maxChange = math.Max(maxChange, math.Abs(target[i]-a.shares[i]))
	}
	if maxChange < 0.02 {
		if a.state != "adapting" {
			a.state = "balanced"
		}
		return
	} // don't chase small measurement differences
	step := math.Min(1, 0.05/maxChange)
	for i := range a.shares {
		a.shares[i] += step * (target[i] - a.shares[i])
	}
	a.state = "adapting"
}
