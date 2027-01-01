package proxy

import (
	"fmt"
	"reflect"
)

// SchedulingConfig changes only the aggregation pool. Explicit NIC channels
// and established TCP flows retain their bindings. UDP flows stay bound except
// for evidence-based recovery while latency-first is selected.
type SchedulingConfig struct {
	Suspended bool                `json:"suspended,omitempty"`
	Exhausted *UsageNotice        `json:"quota_exhausted,omitempty"`
	Limits    map[string]AppLimit `json:"app_limits,omitempty"`
	Strategy  string              `json:"strategy,omitempty"`
	Weighted  bool                `json:"weighted"`
	Adapters  []Adapter           `json:"adapters"`
}

func ValidateScheduling(config SchedulingConfig) (SchedulingConfig, error) {
	strategy, err := NormalizeStrategy(config.Strategy, config.Weighted)
	if err != nil {
		return SchedulingConfig{}, err
	}
	config.Strategy = strategy
	config.Weighted = strategy == StrategyWeighted
	for _, adapter := range config.Adapters {
		if adapter.Weight < 1 || adapter.Weight > 100 {
			return SchedulingConfig{}, fmt.Errorf("adapter %q weight must be between 1 and 100", adapter.Name)
		}
	}
	normalized, err := normalizeConfig(Config{Adapters: config.Adapters})
	if err != nil {
		return SchedulingConfig{}, err
	}
	config.Adapters = normalized.Adapters
	return config, nil
}

func (s *scheduler) snapshot() SchedulingConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *scheduler) snapshotLocked() SchedulingConfig {
	return SchedulingConfig{Suspended: s.suspended, Strategy: s.strategy, Weighted: s.weighted, Adapters: append([]Adapter(nil), s.adapters...)}
}

// The pool is replaced as a unit on configuration changes. Internal dialers
// may keep a read-only view while connecting, without copying every adapter.
func (s *scheduler) adapterPool() []Adapter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.adapters
}

func (s *scheduler) update(config SchedulingConfig) SchedulingConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.snapshotLocked()
	if reflect.DeepEqual(previous, config) {
		return previous
	}
	for key := range s.targets.entries {
		s.targets.forget(key)
	}
	s.targets.resetAt = s.health.now()
	s.handshakes.clear()
	s.retryMiss = nil
	for _, table := range []*performanceTable{s.performance, s.udpPerformance} {
		if table == nil {
			continue
		}
		table.mu.Lock()
		if s.strategy != config.Strategy || !table.allocation.matches(config.Adapters) {
			table.allocation = adaptiveAllocation{}
		}
		table.mu.Unlock()
	}
	s.health.mu.Lock()
	for _, adapter := range config.Adapters {
		s.health.addPathsLocked(adapter)
		if s.health.adapters[adapter.Name] == nil {
			s.health.adapters[adapter.Name] = &adapterHealth{domains: make(map[string]*domainHealth)}
		}
	}
	s.health.mu.Unlock()
	s.adapters = append([]Adapter(nil), config.Adapters...)
	s.scratch = make([]Adapter, 0, len(s.adapters))
	s.weighted = config.Weighted
	s.suspended = config.Suspended
	s.setStrategy(config.Strategy)
	s.nextBySize = make([]int, len(s.adapters)+1)
	s.currentWeight = make(map[string]int, len(config.Adapters))
	return previous
}

func (s *Server) UpdateScheduling(config SchedulingConfig) (SchedulingConfig, error) {
	next, err := ValidateScheduling(config)
	if err != nil {
		return SchedulingConfig{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return SchedulingConfig{}, fmt.Errorf("proxy engine is not running")
	}
	previous := s.scheduler.update(next)
	// Keep explicit NIC channels observable even when removed from the pool.
	bindings := append([]Adapter(nil), next.Adapters...)
	for _, scheduler := range s.schedulers {
		if scheduler != s.scheduler {
			bindings = append(bindings, scheduler.snapshot().Adapters...)
		}
	}
	s.health.retainPaths(bindings)
	s.performance.retain(bindings)
	s.udpPerformance.retain(bindings)
	return previous, nil
}
