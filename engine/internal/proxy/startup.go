package proxy

import (
	"context"
	"time"
)

// Consumers that arrive together can use a short prefix of the first real
// downloads. Never create a probe connection or replay an application request.
const startupBudget = 200 * time.Millisecond
const startupWindow = 50 * time.Millisecond
const startupSlots = 4 // Includes the initial streams. Excess callers never wait.

type tcpArrival struct {
	recovery bindingKey
	target   string // Kept even when the remaining budget disables startup sampling.
	endpoint string
	observed *tcpBurst
	wait     time.Duration
	limit    time.Time
}

// One burst per full TCP binding pair, protected by performanceTable.mu.
// Only endpoint equality matters. No URL, payload or target goes into telemetry.
type tcpBurst struct {
	endpoint          string
	started, sampleAt time.Time
	leases            [2]*performanceLease
	bytes             [2]uint64
	blocked           [2]int64
	prior             [2]float64
	reference         [2]float64
	peak              float64
	primary           int // -1 compares both links, otherwise verify a local preference
	selected          int
	arrivals          int
	overflow          bool
	trial             *performanceLease
	issued            int
	done              bool
	verified          bool
	weakFor           time.Duration
}

// Never sleep while holding the scheduler or performance lock. Revalidate
// routing, eligibility and binding identity after each wait.
func (s *scheduler) dialSelection(ctx context.Context, excluded map[string]struct{}, domain, host, endpoint string, recovery bindingKey) (Adapter, *performanceLease, bool) {
	req := tcpArrival{endpoint: endpoint, target: endpoint, recovery: recovery}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 2*startupBudget {
		req.endpoint = ""
	}
	for {
		if ctx.Err() != nil {
			return Adapter{}, nil, false
		}
		a, l, ok := s.tcpAttempt(&req, excluded, domain, host)
		if req.wait <= 0 {
			return a, l, ok
		}
		timer := time.NewTimer(req.wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return Adapter{}, nil, false
		}
	}
}

// Caller holds scheduler.mu and has checked family, retry, policy and health.
func (s *scheduler) burstTCP(req *tcpArrival, pool []Adapter) (Adapter, *performanceLease, bool) {
	p := s.performance
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	a := &p.allocation
	if !a.matches(pool) {
		a.reset(pool, now)
	}
	chosen := -1
	if req.endpoint != "" && !p.disableStartup && !now.Before(a.cooldownUntil) && !a.elastic.resuming {
		chosen = a.startChoice(req, s.links, pool, now)
		if req.wait > 0 {
			return Adapter{}, nil, false
		}
	}
	fallback, ok := s.selectLocked(pool)
	if !ok {
		return Adapter{}, nil, false
	}
	var destination uint64
	if req.target != "" && s.unrestricted(pool[0]) && s.unrestricted(pool[1]) {
		destination = responseKey(req.target)
	}
	adapter, lease := p.acquireModeLocked(pool, true, true, fallback, chosen, destination, pool)
	b := a.burst
	if b == nil || b.done || b.endpoint != req.endpoint {
		return adapter, lease, true
	}
	// Extra callers may already have opened several connections. Preserve
	// the original leases so both windows measure the same streams.
	if b.issued == 0 || b.primary < 0 && b.issued == 1 {
		index := 0
		if adapter.Name == pool[1].Name {
			index = 1
		}
		b.leases[index] = lease
		b.blocked[index] = lease.link.blocked.Load()
		b.issued++
		// On a failed preference the next arrival must try the other link.
		if b.issued == 1 {
			s.nextBySize[len(pool)] = 1 - index
		}
	} else if b == req.observed && b.overflow && chosen >= 0 {
		b.trial = lease
		b.issued++
	}
	return adapter, lease, true
}

func (a *adaptiveAllocation) startChoice(req *tcpArrival, policies map[string]*policyLink, pool []Adapter, now time.Time) int {
	b := a.burst
	if b != nil && !b.verified && now.Sub(b.started) > startupBudget+startupWindow {
		a.burst = nil
		b = nil
	}
	if b == nil {
		if req.observed != nil || a.elastic.usable(now) || a.slots[0].open+a.slots[1].open != 0 {
			return -1
		}
		b = &tcpBurst{endpoint: req.endpoint, started: now, primary: -1, selected: -1}
		// These are optional user estimates of actual WAN download rates.
		// Never infer them from adapter order, interface speed or route metric.
		for i, x := range pool {
			if link := policies[x.Name]; link != nil && link.rule.Role == "always" {
				b.reference[i] = float64(link.rule.ReferenceMbps) * 125000
			}
		}
		for i := range b.reference {
			if b.reference[1-i] > 0 && b.reference[i] >= 4*b.reference[1-i] {
				b.primary = i
			}
		}
		a.burst = b
	}
	if b.endpoint != req.endpoint || now.Before(b.started) || req.observed != nil && req.observed != b {
		return -1
	}
	if b.done {
		if b.overflow && b.issued < startupSlots {
			if req.observed != b {
				return -1
			}
			return b.shareStart(a.slots)
		}
		if b.verified {
			return a.preferredStart(b, now)
		}
		if b.issued < startupSlots && now.Sub(b.started) <= startupBudget+startupWindow {
			b.issued++
			return b.selected
		}
		return -1
	}
	if b.issued == 0 {
		return b.primary
	}
	if b.primary < 0 && b.issued == 1 {
		return -1
	}
	if req.observed == nil {
		if b.arrivals+b.issued >= startupSlots {
			// Fall through to normal scheduling without cancelling the two
			// measurements already in progress.
			b.overflow = true
			return -1
		}
		b.arrivals++
		req.observed = b
		req.limit = b.started.Add(startupBudget)
	}
	if b.trial != nil {
		if dt := now.Sub(b.sampleAt); dt < startupWindow && now.Before(req.limit) {
			req.wait = min(startupWindow-dt, req.limit.Sub(now))
			return -1
		}
		choice := b.confirmTrial(a, now)
		b.done = true
		b.issued++
		b.leases = [2]*performanceLease{}
		b.trial = nil
		return choice
	}
	if b.measure(a, now) {
		b.leases = [2]*performanceLease{}
		b.done = true
		if b.overflow {
			return b.shareStart(a.slots)
		}
		b.issued++
		return b.selected
	}
	if b.overflow && req.limit.Sub(now) >= startupWindow && b.sampleAt.Equal(now) {
		if i := b.tryExtra(a.slots); i >= 0 {
			return i
		}
	}
	// Poll while waiting for the connections to attach. Once sampling,
	// wake at the next usable boundary, shared by all waiting callers.
	// A silent or insufficient window still needs two full successors.
	at := b.sampleAt
	if at.IsZero() {
		at = now
		req.wait = 20 * time.Millisecond
	} else {
		req.wait = startupWindow - now.Sub(at)
	}
	needed := startupWindow
	if !b.usableWindow(b.prior) {
		needed += startupWindow
	}
	if req.limit.Sub(at) < needed {
		b.done = true
		b.issued++
		b.leases = [2]*performanceLease{}
		req.wait = 0
		return -1
	}
	return -1
}

func (b *tcpBurst) usableWindow(rate [2]float64) bool {
	if i := b.primary; i >= 0 {
		// A preference is a hint. A weak first connection must not
		// capture the remaining reservations.
		floor := max(1024*1024, 1.5*b.reference[1-i], min(0.4*b.reference[i], 6*1024*1024))
		return rate[i] >= floor
	}
	return min(rate[0], rate[1]) >= 128*1024 && max(rate[0], rate[1]) >= 1024*1024
}

// Demand must be sustained in two common time windows. Handshake time,
// idle sockets and client-side stalls are not measurements of capacity.
func (b *tcpBurst) measure(a *adaptiveAllocation, now time.Time) bool {
	var current [2]uint64
	for i, l := range b.leases {
		if l == nil {
			if b.primary < 0 {
				return true
			}
			continue
		}
		if l.finished || l.link.windowBlocked || time.Duration(l.link.blocked.Load()-b.blocked[i]) > startupWindow/2 {
			return true
		}
		if !l.attached {
			return false
		}
		current[i] = l.bytes.Load()
	}
	if b.sampleAt.IsZero() {
		b.sampleAt = now
		b.bytes = current
		return false
	}
	dt := now.Sub(b.sampleAt)
	if dt < startupWindow {
		return false
	}
	var rate [2]float64
	for i, l := range b.leases {
		if l != nil {
			rate[i] = float64(current[i]-b.bytes[i]) / dt.Seconds()
		}
	}
	b.bytes, b.sampleAt = current, now
	prev := b.prior
	b.prior = rate
	if !b.usableWindow(prev) || !b.usableWindow(rate) {
		return false
	}
	if b.primary >= 0 {
		i := b.primary
		b.verified, b.selected = true, i
		b.peak = max(prev[i], rate[i])
		b.prior[i] = min(prev[i], rate[i])
		a.seedStream(i, b.prior[i], b.started, now)
		return true
	}
	for i := range rate {
		a.seedStream(i, min(prev[i], rate[i]), b.started, now)
		if prev[i] >= 1.5*prev[1-i] && rate[i] >= 1.5*rate[1-i] {
			b.selected = i
		}
	}
	return true
}

// For a larger burst, release one of the two remaining requests after
// the first useful window. The other request can still restore an even split.
// A single observation never justifies an extra slot by itself.
func (b *tcpBurst) tryExtra(slots []tcpOccupancy) int {
	if b.primary >= 0 || b.issued != 2 || slots[0].open != slots[1].open || slots[0].open < 3 {
		return -1
	}
	for i, rate := range b.prior {
		if rate >= 1024*1024 && b.prior[1-i] >= 128*1024 && rate >= 1.5*b.prior[1-i] {
			return i
		}
	}
	return -1
}

// Only bias the last reservation if the new stream also delivered data
// and the original one retained its rate under the extra load.
func (b *tcpBurst) confirmTrial(a *adaptiveAllocation, now time.Time) int {
	i := 0
	if b.trial.link == b.leases[1].link {
		i = 1
	}
	dt := now.Sub(b.sampleAt)
	previous, peer := b.prior[i], b.prior[1-i]
	if b.trial.attached && !b.trial.finished && dt >= startupWindow && now.Sub(b.started) <= startupBudget &&
		a.slots[i].open == a.slots[1-i].open+1 && b.measure(a, now) && b.selected == i {
		trial := float64(b.trial.bytes.Load()) / dt.Seconds()
		current := b.prior[i]
		if current >= .95*previous && trial >= .5*previous {
			return i
		}
		// If the original stream missed a batch, the new stream must
		// independently sustain 95% of the old rate. Charge the dip to
		// every existing stream and subtract the other path's yield.
		loss := float64(a.slots[1-i].open) * (previous - current)
		gain := min(trial, current) - loss - max(peer, b.prior[1-i])
		if current >= .90*previous && trial >= .95*previous && gain >= .5*previous {
			return i
		}
	}
	return 1 - i
}

// When only the preferred link was sampled, its configured rate must
// still have headroom before moving one slot away from an even split.
func (b *tcpBurst) shareStart(slots []tcpOccupancy) int {
	remaining := startupSlots - b.issued
	b.issued++
	i := b.selected
	if i < 0 {
		return -1
	}
	total := slots[0].open + slots[1].open + remaining
	want := (total + 1) / 2
	// A partial first window can understate demand. Both windows must
	// leave room under the configured reference for an extra stream.
	if b.verified && total >= 2*startupSlots && total%2 == 0 && b.peak*float64(want) < b.reference[i]*.95 {
		want++
	}
	if slots[i].open < want {
		return i
	}
	return 1 - i
}

// The prefix establishes only a per-stream peak. It does not count as a
// full measurement or qualify the link for ordinary adaptive scheduling.
func (a *adaptiveAllocation) seedStream(i int, rate float64, started, now time.Time) {
	if a.elastic.samples == nil {
		a.elastic.samples = make([]elasticSample, 2)
	}
	if a.elastic.updated.IsZero() {
		a.elastic.updated = started
	}
	if x := &a.elastic.samples[i]; x.windows == 0 {
		x.peak = rate
		x.last = now
	}
}

// A verified preference can outlive the conditions that justified it.
// Require a sustained fall under concurrent demand. A single stream finishing,
// client backpressure or a very small standby link cannot justify a trial.
func (b *tcpBurst) observePreference(a *adaptiveAllocation, links map[bindingKey]*linkPerformance, now time.Time, elapsed time.Duration) {
	i := b.primary
	s, x := a.slots[i], a.elastic.samples[i]
	link := links[a.keys[i]]
	if link == nil || link.windowBlocked || s.open < 2 || s.bytes < 64*1024 ||
		x.windows < 4 || now.Sub(x.last) > 2*time.Second || a.slots[1-i].open != 0 ||
		a.elastic.samples[1-i].windows > 0 || b.reference[1-i] < b.prior[i]/2 {
		b.weakFor = 0
		return
	}
	rate := float64(s.bytes) / elapsed.Seconds()
	expected := min(b.reference[i], b.prior[i]*float64(s.open))
	// A nominal tie is not enough to risk stranding a long new stream if
	// the original link recovers. Require headroom over actual per-flow yield.
	peerUseful := b.reference[1-i] >= 1.25*rate/float64(s.open)
	if peerUseful && rate < expected/2 && (b.weakFor > 0 || rate < 0.55*x.rate) {
		b.weakFor += min(elapsed, time.Second)
	} else {
		b.weakFor = 0
	}
}

// With an explicitly indicated fast link, admit a small number of parallel
// transfers while it continues to deliver. Once a second link has evidence,
// the ordinary elastic scheduler takes over.
func (a *adaptiveAllocation) preferredStart(b *tcpBurst, now time.Time) int {
	i := b.primary
	e := &a.elastic
	if now.Sub(b.started) > 5*time.Minute || e.warm || len(e.samples) == 2 && e.samples[1-i].windows > 0 {
		a.burst = nil
		return -1
	}
	if b.issued < startupSlots && now.Sub(b.started) < time.Second {
		b.issued++
		return i
	}
	if len(e.samples) != 2 {
		return -1
	}
	x := e.samples[i]
	if x.windows == 0 || now.Sub(x.last) > 2*time.Second || x.rate < 0.5*b.prior[i] {
		a.burst = nil
		return -1
	}
	if b.weakFor >= 3*time.Second && a.slots[1-i].open == 0 {
		b.weakFor = 0
		return 1 - i
	}
	open := a.slots[i].open
	// When the primary is near its reference and another connection
	// would exceed it, invite one secondary transfer and observe the result.
	saturated := x.rate >= 0.85*b.reference[i] && float64(open+1)*b.prior[i] > b.reference[i]*1.1
	if a.slots[1-i].open > 0 || (open < 8 && (open < 2 || !saturated && x.rate > 0.55*b.prior[i]*float64(x.parallel))) {
		return i
	}
	return 1 - i
}
