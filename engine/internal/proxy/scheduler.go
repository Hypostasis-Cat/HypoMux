package proxy

import (
	"sync"
	"sync/atomic"
)

type scheduler struct {
	mu             sync.Mutex
	adapters       []Adapter
	scratch        []Adapter // Candidate storage, only valid while mu is held.
	strategy       string
	performance    *performanceTable
	udpPerformance *performanceTable
	latency        *latencyTable
	weighted       bool
	next           int
	currentWeight  map[string]int
	health         *healthTable

	// latencyWatch mirrors "strategy == StrategyLatency && latency != nil" so the
	// per-datagram path can read it without taking mu. It is republished by
	// setStrategy/setLatency, the only writers of those two fields.
	latencyWatch atomic.Pointer[latencyTable]
}

// setStrategy records the aggregation strategy and republishes the lock-free
// latency snapshot. Callers must hold s.mu, or call it before the scheduler is
// shared with other goroutines.
func (s *scheduler) setStrategy(strategy string) {
	s.strategy = strategy
	s.publishLatency()
}

// setLatency installs the latency table and republishes the lock-free snapshot.
// Callers must hold s.mu, or call it before the scheduler is shared.
func (s *scheduler) setLatency(table *latencyTable) {
	s.latency = table
	s.publishLatency()
}

func (s *scheduler) publishLatency() {
	if s.strategy == StrategyLatency && s.latency != nil {
		s.latencyWatch.Store(s.latency)
		return
	}
	s.latencyWatch.Store(nil)
}

func newScheduler(
	adapters []Adapter,
	weighted bool,
	sharedHealth ...*healthTable,
) *scheduler {
	health := (*healthTable)(nil)
	if len(sharedHealth) > 0 {
		health = sharedHealth[0]
	}
	if health == nil {
		health = newHealthTable(adapters)
	}
	return &scheduler{
		adapters:      append([]Adapter(nil), adapters...),
		scratch:       make([]Adapter, 0, len(adapters)),
		weighted:      weighted,
		currentWeight: make(map[string]int, len(adapters)),
		health:        health,
	}
}

func (s *scheduler) Select(excluded map[string]struct{}) (Adapter, bool) {
	return s.SelectForDomain(excluded, "")
}

func (s *scheduler) SelectForDomain(
	excluded map[string]struct{},
	domain string,
) (Adapter, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.selectLocked(s.candidatesLocked(excluded, domain))
}

func (s *scheduler) candidatesLocked(excluded map[string]struct{}, domain string) []Adapter {
	return s.health.candidates(s.scratch, s.adapters, excluded, domain)
}

func (s *scheduler) selectLocked(candidates []Adapter, target ...string) (Adapter, bool) {
	if len(candidates) == 0 {
		return Adapter{}, false
	}
	if s.strategy == StrategyLatency && s.latency != nil && len(target) > 0 {
		return s.latency.selectAdapter(candidates, target[0]), true
	}
	// A constrained flow (address family, retry or health filtering) has no
	// scheduling choice. Do not reset the rotation for subsequent pool flows.
	if len(candidates) == 1 {
		return candidates[0], true
	}
	if s.strategy == StrategyLatency && s.latency != nil {
		return s.latency.selectAdapter(candidates, ""), true
	}
	if s.weighted {
		return s.selectWeighted(candidates), true
	}
	selected := candidates[s.next%len(candidates)]
	s.next = (s.next + 1) % len(candidates)
	return selected, true
}

func (s *scheduler) MarkFailure(name string) {
	s.health.recordLocalFailure(name)
}

func (s *scheduler) MarkSuccess(name string, domain ...string) {
	value := ""
	if len(domain) > 0 {
		value = domain[0]
	}
	s.health.recordSuccess(name, value)
}

func (s *scheduler) selectWeighted(candidates []Adapter) Adapter {
	total := 0
	best, bestWeight := 0, 0
	for i, adapter := range candidates {
		weight := max(1, adapter.Weight)
		total += weight
		current := s.currentWeight[adapter.Name] + weight
		s.currentWeight[adapter.Name] = current
		if i == 0 || current > bestWeight {
			best, bestWeight = i, current
		}
	}
	s.currentWeight[candidates[best].Name] = bestWeight - total
	return candidates[best]
}

func (s *scheduler) acquireTCP(excluded map[string]struct{}, domain string, target ...string) (Adapter, *performanceLease, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acquireLocked(s.performance, s.candidatesLocked(excluded, domain), target...)
}

// Only new UDP flows follow changed shares. Established sockets stay bound
// to preserve QUIC/NAT continuity, and learn from their own download replies.
func (s *scheduler) acquireUDP(excluded map[string]struct{}, target string) (Adapter, *performanceLease, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acquireLocked(s.udpPerformance, s.candidatesLocked(excluded, ""), target)
}

// Rotation and reservation must see the same health and exclusion snapshot.
func (s *scheduler) acquireLocked(table *performanceTable, candidates []Adapter, target ...string) (Adapter, *performanceLease, bool) {
	fallback, ok := s.selectLocked(candidates, target...)
	if !ok || table == nil {
		return fallback, nil, ok
	}
	adapter, lease := table.acquire(candidates, s.strategy == StrategyAdaptive, fallback, s.adapters)
	return adapter, lease, true
}
