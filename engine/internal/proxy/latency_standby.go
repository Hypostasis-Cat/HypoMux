package proxy

import (
	"strings"
	"time"
)

// Keep standby samples inside latencyFreshness. An active destination or an
// unhealthy primary restores the normal one-second cadence on the next tick.
const standbyProbeInterval = 5 * time.Second

type latencyProbePool struct {
	gameOnly           bool
	adapters           []Adapter
	idle               map[string]bool
	primary4, primary6 []bindingKey
}

// Filter a private scheduler snapshot before taking the latency table lock.
// Keep probing a backup normally if it is the only path for an address family.
func (s *scheduler) probePool(adapters []Adapter, now time.Time, gameOnly bool) latencyProbePool {
	pool := latencyProbePool{adapters: adapters[:0], gameOnly: gameOnly}
	for _, a := range adapters {
		l := s.links[a.Name]
		if l != nil {
			if !l.allowed(now) {
				continue
			}
			standby := l.rule.Role == "backup" || gameOnly && l.rule.Role == "busy"
			if standby && l.counters != nil && l.counters.active.Load() == 0 {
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
		if state == nil || state.consecutiveFailures > 0 || state.cooldownUntil.After(now) {
			continue
		}
		k := performanceKey(a)
		if p := h.pathLocked(familyHealthKey{k, "ipv4"}, now); p != nil && p.binding.ConsecutiveFailures == 0 && len(p.rounds) == 0 {
			pool.primary4 = append(pool.primary4, k)
		}
		if p := h.pathLocked(familyHealthKey{k, "ipv6"}, now); p != nil && p.binding.ConsecutiveFailures == 0 && len(p.rounds) == 0 {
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

func (p *latencyTable) standbySkipsLocked(pool latencyProbePool, targets []string, now time.Time) map[latencyKey]bool {
	if len(pool.idle) == 0 || !pool.gameOnly && len(p.targets) != 0 {
		return nil
	}
	if pool.gameOnly {
		for _, seen := range p.targets {
			if now.Sub(seen) < gameTargetIdle {
				return nil
			}
		}
		for _, slot := range p.pending {
			if slot.addr.IsValid() {
				return nil
			}
		}
	}
	skip := make(map[latencyKey]bool)
	mark := func(primaries []bindingKey, refs [2]string) {
		if !p.primaryReadyLocked(primaries, refs, now) {
			return
		}
		ipv6 := refs == latencyReferencesIPv6
		// Five seconds exceeds the three-second peer reply window. Wake
		// after the first lost target probe, even if both references and
		// another primary are healthy. The next two samples can confirm it.
		if pool.gameOnly {
			for _, target := range targets {
				if strings.Contains(target, ":") != ipv6 {
					continue
				}
				for _, primary := range primaries {
					v := p.values[latencyKey{primary, target}]
					if !v.LastReply.IsZero() && (v.Failures > 0 || now.Sub(v.LastReply) > 2*time.Second) {
						return
					}
				}
			}
		}
		for _, target := range targets {
			if strings.Contains(target, ":") != ipv6 {
				continue
			}
			for _, a := range pool.adapters {
				if !pool.idle[a.Name] {
					continue
				}
				key := latencyKey{performanceKey(a), target}
				v := p.values[key]
				if v.fresh(now) && now.Sub(v.Updated) < standbyProbeInterval && (latencyReference(target) || v.Failures == 0) {
					skip[key] = true
				}
			}
		}
	}
	mark(pool.primary4, latencyReferences)
	mark(pool.primary6, latencyReferencesIPv6)
	return skip
}
