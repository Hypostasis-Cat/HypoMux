package proxy

import "time"

// Keep standby samples inside latencyFreshness. An active destination or an
// unhealthy primary restores the normal one-second cadence on the next tick.
const standbyProbeInterval = 5 * time.Second

type latencyProbePool struct {
	adapters           []Adapter
	idle               map[string]bool
	primary4, primary6 []bindingKey
}

// Filter a private scheduler snapshot before taking the latency table lock.
// Keep probing a backup normally if it is the only path for an address family.
func (s *scheduler) probePool(adapters []Adapter, now time.Time) latencyProbePool {
	pool := latencyProbePool{adapters: adapters[:0]}
	for _, a := range adapters {
		l := s.links[a.Name]
		if l != nil {
			if !l.allowed(now) {
				continue
			}
			if l.rule.Role == "backup" && l.counters != nil && l.counters.active.Load() == 0 {
				if pool.idle == nil {
					pool.idle = make(map[string]bool)
				}
				pool.idle[a.Name] = true
			}
		}
		pool.adapters = append(pool.adapters, a)
	}
	if len(pool.idle) == 0 {
		return pool
	}
	h := s.health
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, a := range pool.adapters {
		if l := s.links[a.Name]; l != nil && l.rule.Role != "always" {
			continue
		}
		state := h.adapters[a.Name]
		if state == nil || state.timeoutFailures > 0 || state.consecutiveFailures > 0 || state.cooldownUntil.After(now) {
			continue
		}
		k := performanceKey(a)
		if a.SourceIP != "" && h.families[familyHealthKey{k, "ipv4"}].ConsecutiveFailures == 0 {
			pool.primary4 = append(pool.primary4, k)
		}
		if a.SourceIPv6 != "" && h.families[familyHealthKey{k, "ipv6"}].ConsecutiveFailures == 0 {
			pool.primary6 = append(pool.primary6, k)
		}
	}
	return pool
}

// Require both recent replies on the same primary. Never combine evidence
// across bindings or families, or slow down the initial three-sample warmup.
func (p *latencyTable) primaryReadyLocked(primaries []bindingKey, refs [2]string, now time.Time) bool {
	replied := func(k bindingKey, target string) bool {
		v := p.values[latencyKey{k, target}]
		return v.fresh(now) && v.Failures == 0 && now.Sub(v.LastReply) <= 2*time.Second
	}
	for _, k := range primaries {
		if replied(k, refs[0]) && replied(k, refs[1]) {
			return true
		}
	}
	return false
}

func (p *latencyTable) standbySkipsLocked(pool latencyProbePool, now time.Time) map[latencyKey]bool {
	if len(pool.idle) == 0 || len(p.targets) != 0 {
		return nil
	}
	skip := make(map[latencyKey]bool)
	mark := func(primaries []bindingKey, refs [2]string) {
		if !p.primaryReadyLocked(primaries, refs, now) {
			return
		}
		for _, a := range pool.adapters {
			if !pool.idle[a.Name] {
				continue
			}
			for _, target := range refs {
				key := latencyKey{performanceKey(a), target}
				v := p.values[key]
				if v.fresh(now) && now.Sub(v.Updated) < standbyProbeInterval {
					skip[key] = true
				}
			}
		}
	}
	mark(pool.primary4, latencyReferences)
	mark(pool.primary6, latencyReferencesIPv6)
	return skip
}
