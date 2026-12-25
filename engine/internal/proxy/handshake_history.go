package proxy

import (
	"net/netip"
	"sync/atomic"
	"time"
)

const (
	normalHandshakeDelay = 4 * connectionAttemptDelay
	maxHandshakeTargets  = 64
)

// Timing hints are independent of real timeout evidence. They never skip a
// route, authorize a metered race or affect adapter health. Under scheduler.mu.
type handshakeHistory struct {
	active  atomic.Bool
	entries map[netip.AddrPort]handshakeTiming
}

type handshakeTiming struct {
	first, peer    bindingKey
	lastWin, delay time.Duration
	after, until   time.Time
}

func (h *handshakeHistory) delay(target string, first, peer Adapter, now time.Time) time.Duration {
	if len(h.entries) > 0 {
		t := h.entries[literalEndpoint(target)]
		if t.delay > 0 && now.Before(t.until) && !now.Before(t.after) &&
			t.first == performanceKey(first) && t.peer == performanceKey(peer) {
			return t.delay
		}
	}
	return normalHandshakeDelay
}

func (h *handshakeHistory) clear() {
	clear(h.entries)
	h.active.Store(false)
}

func (h *handshakeHistory) prune(now time.Time) {
	for key, t := range h.entries {
		if !now.Before(t.until) {
			delete(h.entries, key)
		}
	}
	h.active.Store(len(h.entries) != 0)
}

// Retain only a cutoff until expiry so a late result from an older race
// cannot reinstate a hint after the primary has already recovered.
func (h *handshakeHistory) resetOnResult(key netip.AddrPort, winner Adapter, started, now time.Time) {
	t, ok := h.entries[key]
	if ok && !started.Before(t.after) && (winner.Name == "" || performanceKey(winner) == t.first) {
		h.entries[key] = handshakeTiming{after: now, until: t.until}
	}
}

func (s *scheduler) recordPeerWin(target string, first, peer Adapter, started time.Time, elapsed time.Duration) {
	key := literalEndpoint(target)
	if !key.IsValid() || elapsed < 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.explicit || s.strategy != StrategyElastic || len(s.adapters) != 2 || started.Before(s.targets.resetAt) ||
		!s.unrestricted(first) || !s.unrestricted(peer) {
		return
	}
	x, y := performanceKey(first), performanceKey(peer)
	a, b := performanceKey(s.adapters[0]), performanceKey(s.adapters[1])
	if !(x == a && y == b || x == b && y == a) {
		return
	}
	h, now := &s.handshakes, s.health.now()
	t, found := h.entries[key]
	// A concurrent burst provides at most one independent observation.
	if started.Before(t.after) {
		return
	}
	if !found && len(h.entries) >= maxHandshakeTargets {
		h.prune(now)
		if len(h.entries) >= maxHandshakeTargets {
			return
		}
	}
	if !now.Before(t.until) || t.first != x || t.peer != y {
		// A fixed lifetime also lets a slower recovered primary try again
		// with the full normal delay even if the alternate always wins.
		t = handshakeTiming{first: x, peer: y, until: now.Add(targetEvidenceWindow)}
	} else {
		// A local dial can finish inside one clock tick. A measured zero
		// is still a completed handshake, not a missing observation.
		// Allow three times the slower of two recent peer handshakes,
		// with a floor to avoid racing every short-lived request.
		t.delay = min(normalHandshakeDelay, 3*max(t.lastWin, elapsed))
		t.delay = max(t.delay, connectionAttemptDelay/2)
	}
	t.lastWin, t.after = elapsed, now
	if h.entries == nil {
		h.entries = make(map[netip.AddrPort]handshakeTiming)
	}
	h.entries[key] = t
	h.active.Store(true)
}
