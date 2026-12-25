package proxy

import (
	"context"
	"fmt"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const (
	StrategyRoundRobin = "round-robin"
	StrategyWeighted   = "weighted"
	StrategyAdaptive   = "adaptive-throughput"
	StrategyElastic    = "elastic-throughput"
)

func NormalizeStrategy(strategy string, weighted bool) (string, error) {
	if strategy == "" {
		if weighted {
			return StrategyWeighted, nil
		}
		return StrategyRoundRobin, nil
	}
	switch strategy {
	case StrategyRoundRobin, StrategyWeighted, StrategyAdaptive, StrategyElastic, StrategyLatency:
		return strategy, nil
	default:
		return "", fmt.Errorf("unknown scheduling strategy %q", strategy)
	}
}

type bindingKey struct {
	name, ip, ipv6 string
	index, index6  int
}

func performanceKey(a Adapter) bindingKey {
	return bindingKey{a.Name, a.SourceIP, a.SourceIPv6, a.IfIndex, a.IPv6IfIndex}
}

// States are retained by leases, never looked up by adapter name at release.
// Removing/rebinding a NIC retires the state; old transfers cannot debit a new one.
type linkPerformance struct {
	downloadDemand
	uploaders         int
	finishedTransfers int
	windowTransfers   int
	windowBlocked     bool
	windowRate        float64
	leases            map[*performanceLease]struct{}
	load              int
	bytes             atomic.Uint64
	blocked           atomic.Int64
	lastBytes         uint64
	lastBlocked       int64
	lastSample        time.Time
	rate              float64
	samples           int
	updated           time.Time
}
type performanceTable struct {
	demandRates    map[string]float64
	disableStartup bool
	reuseRecent    bool
	udp            bool
	allocation     adaptiveAllocation
	mu             sync.Mutex
	links          map[bindingKey]*linkPerformance
	now            func() time.Time
	decisions      uint64
	reasons        map[string]uint64
}
type performanceLease struct {
	table         *performanceTable
	link          *linkPerformance
	upload        *atomic.Uint64
	lastUpload    uint64
	uploadSamples int
	bytes         atomic.Uint64
	lastBytes     uint64
	started       time.Time
	activeUntil   time.Time
	slot          *tcpOccupancy // Points into one allocation generation, never a replacement pool.
	attached      bool
	finished      bool
	counted       bool
	occupied      bool
}

func newPerformanceTable() *performanceTable {
	return &performanceTable{links: make(map[bindingKey]*linkPerformance), now: time.Now, reasons: make(map[string]uint64)}
}

func newUDPPerformanceTable() *performanceTable {
	p := newPerformanceTable()
	// QUIC multiplexes transfers in one flow. Keep TCP's stricter demand gate
	// separate, while requiring sustained traffic on every UDP candidate.
	p.udp = true
	return p
}
func (p *performanceTable) link(a Adapter) *linkPerformance {
	k := performanceKey(a)
	l := p.links[k]
	if l == nil {
		l = &linkPerformance{leases: make(map[*performanceLease]struct{}), lastSample: p.now()}
		p.links[k] = l
	}
	return l
}
func (p *performanceTable) retain(adapters []Adapter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	keep := make(map[bindingKey]bool, len(adapters))
	for _, a := range adapters {
		keep[performanceKey(a)] = true
	}
	for key := range p.links {
		if !keep[key] {
			delete(p.links, key)
		}
	}
}

// Selection and reservation share a lock. Legacy selection is never overridden.
func (p *performanceTable) acquire(candidates []Adapter, adaptive bool, fallback Adapter, pools ...[]Adapter) (Adapter, *performanceLease) {
	return p.acquireMode(candidates, adaptive, false, fallback, pools...)
}
func (p *performanceTable) acquireMode(candidates []Adapter, adaptive, elastic bool, fallback Adapter, pools ...[]Adapter) (Adapter, *performanceLease) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.acquireModeLocked(candidates, adaptive, elastic, fallback, -1, pools...)
}
func (p *performanceTable) acquireModeLocked(candidates []Adapter, adaptive, elastic bool, fallback Adapter, startup int, pools ...[]Adapter) (Adapter, *performanceLease) {
	chosen, reason := fallback, "legacy-or-single"
	var slot *tcpOccupancy
	if adaptive && len(candidates) > 1 {
		p.decisions++
		pool := candidates
		if len(pools) > 0 {
			pool = pools[0]
		}
		if !p.allocation.matches(pool) {
			p.allocation.reset(pool, p.now())
		}
		// Family, health and retry filters only remove adapters in pool order.
		// A shorter list uses legacy rotation without training the full pool.
		if len(candidates) == len(pool) {
			chosen = p.allocation.choose(candidates, fallback)

			reason = p.allocation.state
			if p.allocation.balancingTCP() {
				reason = "tcp-replenish"
			}
			if !p.udp {
				if suggested, ok := p.allocation.elasticChoice(chosen, candidates, p.now()); ok {
					if suggested.Name != chosen.Name {
						p.reasons["elastic-alternative"]++
					}
					if elastic {
						chosen, reason = suggested, "elastic-refill"
						if p.allocation.elastic.resuming {
							reason = "elastic-resume"
							p.allocation.elastic.resumed++
						}
					}
				}
				if elastic && startup >= 0 {
					chosen, reason = candidates[startup], "elastic-start"
				}
				slot = p.allocation.slotFor(chosen.Name)
			}
		} else {
			reason = "constrained-pool"
		}
	}
	l := p.link(chosen)
	p.reasons[reason]++
	lease := &performanceLease{table: p, link: l, started: p.now(), counted: true, slot: slot}
	lease.setOccupied(true)
	l.leases[lease] = struct{}{}
	l.load++
	return chosen, lease
}

// Reserve a slot immediately so concurrent dials see each other. At the next
// sample only attached, actively downloading streams retain their slots.
// The owning table's mutex protects both the lease and the slot count.
func (l *performanceLease) setOccupied(active bool) {
	if l.slot == nil || l.occupied == active {
		return
	}
	if active {
		l.slot.open++
	} else {
		l.slot.open--
	}
	l.occupied = active
}

func (l *performanceLease) attach() {
	l.attachReplacing(nil)
}

// Steam may replace the upstream on the same NIC before the first payload.
// Transfer the reservation without counting another scheduling decision.
func (l *performanceLease) attachReplacing(previous *performanceLease) {
	l.table.mu.Lock()
	defer l.table.mu.Unlock()
	if !l.finished {
		if previous != nil && previous.table == l.table && previous.link == l.link && !previous.finished {
			l.slot, l.occupied = previous.slot, previous.occupied
			previous.slot, previous.occupied = nil, false
		}
		l.attached = true
		l.started = l.table.now()
	}
}
func (l *performanceLease) finish() {
	if l == nil {
		return
	}
	l.table.mu.Lock()
	defer l.table.mu.Unlock()
	if l.finished {
		return
	}
	l.finished = true
	if l.uploadSamples == activeUploadSamples {
		l.link.uploaders--
	}
	l.upload = nil
	l.setOccupied(false)
	if delta := l.bytes.Load() - l.lastBytes; delta >= 64*1024 && l.table.now().Sub(l.started) >= 200*time.Millisecond {
		l.link.finishedTransfers++
		if l.attached && l.table.demandRates != nil {
			l.link.completed.add(delta)
		}
		if l.slot != nil && l.attached {
			// A short chunk can finish entirely between two ticks. It shows
			// demand in this window but must not hold a slot after close.
			l.slot.completed++
			l.slot.bytes += delta
		}
	}
	if l.counted {
		l.link.load--
		l.counted = false
	}
	delete(l.link.leases, l)
}
func (p *performanceTable) sample() {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	for key, link := range p.links {
		dt := now.Sub(link.lastSample)
		if dt <= 0 {
			continue
		}
		b, blocked := link.bytes.Load(), link.blocked.Load()
		delta := b - link.lastBytes
		rate := float64(delta) / dt.Seconds()
		valid := delta > 0
		backpressure := time.Duration(blocked-link.lastBlocked) > dt/2
		link.lastBytes, link.lastBlocked, link.lastSample = b, blocked, now
		link.windowRate, link.windowBlocked, link.windowTransfers = rate, backpressure, link.finishedTransfers
		link.finishedTransfers = 0
		demand := link.completed
		link.completed = demandWindow{}
		link.load = 0
		link.uploaders = 0
		for l := range link.leases {
			if l.upload != nil {
				l.sampleUpload(dt)
			}
			b := l.bytes.Load()
			delta := b - l.lastBytes
			if l.slot != nil {
				// Count progress on a crowded slow NIC separately from the
				// stricter 64 KiB per-stream rate learning threshold below.
				l.setOccupied(l.attached && delta >= 8*1024)
				if l.occupied {
					l.slot.bytes += delta
				}
			}
			if delta > 0 {
				if delta >= 64*1024 {
					link.windowTransfers++
					if l.attached && p.demandRates != nil {
						demand.add(delta)
					}
				}
				l.activeUntil = now.Add(3 * time.Second)
			}
			l.lastBytes = b
			l.counted = !l.attached || now.Sub(l.started) < 3*time.Second || now.Before(l.activeUntil)
			if l.counted {
				link.load++
			}
		}
		if p.demandRates != nil {
			link.downloadDemand.observe(now, dt, demand, backpressure, p.demandRates[key.name])
		}
		// Idle/blocked windows are not evidence of a slower network.
		if valid && !backpressure {
			if link.samples == 0 {
				link.rate = rate
			} else {
				link.rate += 0.2 * (rate - link.rate)
			}
			link.rate = math.Max(0, link.rate)
			link.samples++
			link.updated = now
		}
	}
	if b := p.allocation.burst; b != nil {
		// Drop short-lived endpoint and lease references even if the next
		// request is for an unrelated target.
		age := now.Sub(b.started)
		idle := age > 3*time.Second && now.Sub(p.allocation.elastic.lastDemand) > 3*time.Second
		if age < 0 || !b.verified && age > startupBudget+startupWindow || age > 5*time.Minute || idle {
			p.allocation.burst = nil
		}
	}
	p.allocation.elastic.disableStartup = p.disableStartup
	p.allocation.elastic.reuseRecent = p.reuseRecent
	p.allocation.observe(p.links, now, p.udp)
}
func (p *performanceTable) run(ctx context.Context, afterSample func()) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.sample()
			if afterSample != nil {
				afterSample()
			}
		}
	}
}

type SchedulingTelemetry struct {
	UDPState             string                    `json:"udp_state,omitempty"`
	UDPDecisions         map[string]uint64         `json:"udp_decisions,omitempty"`
	UDPLinks             []SchedulingLinkTelemetry `json:"udp_links,omitempty"`
	EffectiveTCPStrategy string                    `json:"effective_tcp_strategy"`
	Latency              []LatencyTelemetry        `json:"latency,omitempty"`
	Strategy             string                    `json:"strategy"`
	UDPStrategy          string                    `json:"udp_strategy"`
	State                string                    `json:"state"`
	Decisions            map[string]uint64         `json:"decisions"`
	Links                []SchedulingLinkTelemetry `json:"links"`
}
type SchedulingLinkTelemetry struct {
	AllocationShare float64 `json:"allocation_share,omitempty"`
	Name            string  `json:"name"`
	DownloadBPS     float64 `json:"download_bps"`
	Load            int     `json:"load"`
	ActiveDownloads int     `json:"active_downloads"`
	Samples         int     `json:"samples"`
	SampleAgeMS     int64   `json:"sample_age_ms"`
}

func (s *scheduler) performanceSnapshot() SchedulingTelemetry {
	s.mu.Lock()
	defer s.mu.Unlock()
	strategy, _ := NormalizeStrategy(s.strategy, s.weighted)
	result := SchedulingTelemetry{Strategy: strategy, EffectiveTCPStrategy: strategy, UDPStrategy: strategy, State: "legacy", Decisions: map[string]uint64{}}
	if adaptiveStrategy(strategy) {
		result.UDPStrategy = StrategyRoundRobin
		result.State = "warming-up"
		result.EffectiveTCPStrategy = StrategyRoundRobin
	}
	if strategy == StrategyLatency && s.latency != nil {
		result.State = "estimating"
		result.UDPState = "estimating"
		result.Latency, result.Decisions = s.latency.snapshot(s.adapters)
		return result
	}
	if s.performance == nil && s.udpPerformance == nil {
		return result
	}
	if s.udpPerformance != nil {
		result.UDPState, result.UDPDecisions, result.UDPLinks, _ = s.udpPerformance.snapshot(s.adapters, strategy)
		if adaptiveStrategy(strategy) && result.UDPState == "adapting" {
			result.UDPStrategy = StrategyAdaptive
		}
	}
	if s.performance != nil {
		var replenishing bool
		result.State, result.Decisions, result.Links, replenishing = s.performance.snapshot(s.adapters, strategy)
		if adaptiveStrategy(strategy) && (result.State == "adapting" || replenishing) {
			result.EffectiveTCPStrategy = strategy
		}
	}
	return result
}

func (p *performanceTable) snapshot(adapters []Adapter, strategy string) (string, map[string]uint64, []SchedulingLinkTelemetry, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := "legacy"
	if adaptiveStrategy(strategy) {
		state = "warming-up"
	}
	if adaptiveStrategy(strategy) && len(p.allocation.keys) > 1 {
		state = p.allocation.state
	}
	decisions := make(map[string]uint64, len(p.reasons))
	for reason, count := range p.reasons {
		decisions[reason] = count
	}
	links := make([]SchedulingLinkTelemetry, 0, len(adapters))
	now := p.now()
	for _, adapter := range adapters {
		key := performanceKey(adapter)
		l := p.links[key]
		item := SchedulingLinkTelemetry{Name: adapter.Name, SampleAgeMS: -1}
		if adaptiveStrategy(strategy) {
			if len(p.allocation.keys) == 0 {
				item.AllocationShare = 1 / float64(len(adapters))
			}
			for i, active := range p.allocation.keys {
				if active == key {
					item.AllocationShare = p.allocation.shares[i]
					item.ActiveDownloads = p.allocation.slots[i].open
					break
				}
			}
		}
		if l != nil {
			item.DownloadBPS, item.Load, item.Samples = l.rate, l.load, l.samples
			if !l.updated.IsZero() {
				item.SampleAgeMS = now.Sub(l.updated).Milliseconds()
			}
		}
		links = append(links, item)
	}
	e := &p.allocation.elastic
	if strategy == StrategyElastic && !now.Before(p.allocation.cooldownUntil) && e.resuming && e.resumed > 0 && !now.Before(e.updated) && now.Sub(e.updated) <= 2*time.Second {
		if _, ok := e.recentFast(now); ok {
			for i := range links {
				links[i].AllocationShare = 0
			}
			return "elastic-resume", decisions, links, true
		}
	}
	if strategy == StrategyElastic && e.usable(now) && !now.Before(p.allocation.cooldownUntil) {
		for i := range links {
			links[i].AllocationShare = 0
		}
		if !p.allocation.elastic.ready {
			return "elastic-warmup", decisions, links, true
		}
		return "elastic-refill", decisions, links, true
	}
	return state, decisions, links, p.allocation.balancingTCP()
}

type leasedConn struct {
	net.Conn
	lease *performanceLease
}

func (c *leasedConn) Close() error { c.lease.finish(); return c.Conn.Close() }
func (c *leasedConn) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return nil
}

type performanceWriter struct {
	writer interface{ Write([]byte) (int, error) }
	lease  *performanceLease
}

func (w performanceWriter) Write(b []byte) (int, error) {
	start := time.Now()
	n, err := w.writer.Write(b)
	w.lease.link.blocked.Add(int64(time.Since(start)))
	if n > 0 {
		w.lease.bytes.Add(uint64(n))
		w.lease.link.bytes.Add(uint64(n))
	}
	return n, err
}
