package proxy

import (
	"sync"
	"sync/atomic"
	"time"
)

type scheduler struct {
	links          map[string]*policyLink
	explicit       bool
	policyPoolSize int // only set for an unfiltered set of role-eligible links, under mu
	sticky         map[string]stickyEntry
	retryMiss      *literalMiss
	targets        targetHistory
	handshakes     handshakeHistory
	mu             sync.Mutex
	adapters       []Adapter
	scratch        []Adapter // Candidate storage, only valid while mu is held.
	strategy       string
	performance    *performanceTable
	udpPerformance *performanceTable
	latency        *latencyTable
	game           *latencyTable // optional UDP-only view of latency, fixed at startup
	weighted       bool
	suspended      bool  // All selected interfaces are offline. Keep listeners and existing flows.
	nextBySize     []int // Independent round-robin cursors for each candidate count.
	currentWeight  map[string]int
	health         *healthTable

	// latencyWatch publishes the pool-wide latency strategy, independently of game, so the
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
		nextBySize:    make([]int, len(adapters)+1),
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
	if s.suspended {
		return nil
	}
	if len(s.links) > 0 {
		return s.policyCandidates(excluded, domain, nil)
	}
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
	// A retry on [B,C] must not reset the next primary for [A,B,C].
	// Otherwise a failed A,C pair can skip a healthy B indefinitely.
	n := len(candidates)
	index := s.nextBySize[n]
	s.nextBySize[n] = (index + 1) % n
	return candidates[index], true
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
	return s.tcpAttempt(nil, excluded, domain, target...)
}
func (s *scheduler) tcpAttempt(req *tcpArrival, excluded map[string]struct{}, domain string, target ...string) (Adapter, *performanceLease, bool) {
	if req != nil {
		req.wait = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req != nil && domain == "" && len(excluded) == 0 {
		if peer, ok := s.targetPeer(req.target); ok {
			return s.acquireLocked(s.performance, []Adapter{peer}, target...)
		}
	}
	pool := s.candidatesLocked(excluded, domain)
	if req != nil && req.recovery.name != "" {
		for i, a := range pool {
			if performanceKey(a) == req.recovery {
				return s.acquireLocked(s.performance, pool[i:i+1], target...)
			}
		}
	}
	if v, ok := s.sticky[domain]; ok && time.Now().Before(v.until) {
		for i, a := range pool {
			if performanceKey(a) == v.key {
				return s.acquireLocked(s.performance, pool[i:i+1], target...)
			}
		}
	}
	if req != nil && s.strategy == StrategyElastic && s.performance != nil && !s.explicit && len(excluded) == 0 && len(pool) == 2 && len(s.adapters) == 2 {
		return s.burstTCP(req, pool)
	}
	return s.acquireLocked(s.performance, pool, target...)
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
	pool := s.adapters
	if len(s.links) > 0 && s.policyPoolSize == len(candidates) {
		pool = candidates
	}
	adapter, lease := table.acquireMode(candidates, adaptiveStrategy(s.strategy), s.strategy == StrategyElastic, fallback, pool)
	return adapter, lease, true
}
