package proxy

import (
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/expiry"
)

const (
	targetEvidenceWindow = 15 * time.Second
	targetRetryDelay     = 5 * time.Second
	maxTargetTimeouts    = 256
)

// Only the shared scheduler owns destination evidence. Keep IPs out of
// snapshots and logs. scheduler.mu protects all fields except the fast path.
type targetHistory struct {
	active  atomic.Bool
	entries map[netip.AddrPort]targetFailure
	expiry  expiry.Index[netip.AddrPort]
	resetAt time.Time
}

type targetFailure struct {
	failed, peer bindingKey
	confirmed    bool
	recoveredAt  time.Time
}

func literalEndpoint(target string) netip.AddrPort {
	ap, err := netip.ParseAddrPort(target)
	if err != nil || ap.Port() == 0 || ap.Addr().Zone() != "" {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}

func (h *targetHistory) forget(key netip.AddrPort) {
	h.expiry.Delete(key)
	delete(h.entries, key)
	h.active.Store(len(h.entries) > 0)
}

func (h *targetHistory) prune(now time.Time) {
	for {
		key, ok := h.expiry.PopExpired(now)
		if !ok {
			break
		}
		delete(h.entries, key)
	}
	if len(h.entries) == 0 {
		h.active.Store(false)
	}
}

func (s *scheduler) expireTargets() {
	if !s.targets.active.Load() && !s.handshakes.active.Load() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.health.now()
	s.targets.prune(now)
	s.handshakes.prune(now)
}

// Learn only from a real timeout with a successful peer in the same request.
// Success on the recovered link clears its record. Successes on the preferred
// link must never extend the retry deadline.
func (s *scheduler) targetResult(target string, winner, timedOut Adapter, started time.Time) {
	h := &s.targets
	if timedOut.Name == "" && !h.active.Load() && !s.handshakes.active.Load() {
		return
	}
	key := literalEndpoint(target)
	if !key.IsValid() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.explicit || len(s.adapters) != 2 || started.Before(h.resetAt) {
		return
	}
	now := s.health.now()
	s.handshakes.resetOnResult(key, winner, started, now)
	h.prune(now)
	entry, found := h.entries[key]
	if started.Before(entry.recoveredAt) {
		return
	}
	if found && (entry.failed == performanceKey(winner) || winner.Name == "") {
		// Drop the preference now. Keep only a short cutoff for older
		// in-flight results from this exact destination, not other traffic.
		entry = targetFailure{recoveredAt: now}
		h.entries[key] = entry
		h.expiry.Set(key, now.Add(targetRetryDelay))
	}
	if timedOut.Name == "" || winner.Name == "" {
		return
	}
	failed, peer := performanceKey(timedOut), performanceKey(winner)
	a, b := performanceKey(s.adapters[0]), performanceKey(s.adapters[1])
	if !(failed == a && peer == b || failed == b && peer == a) {
		return
	}
	if h.entries == nil {
		h.entries = make(map[netip.AddrPort]targetFailure)
	}
	if entry.confirmed {
		return
	}
	if !found && len(h.entries) >= maxTargetTimeouts {
		oldest, _, _ := h.expiry.First()
		h.forget(oldest)
	}
	ttl := targetEvidenceWindow
	confirmed := entry.failed == failed && entry.peer == peer
	if confirmed {
		ttl = targetRetryDelay
	}
	h.entries[key] = targetFailure{failed: failed, peer: peer, confirmed: confirmed, recoveredAt: entry.recoveredAt}
	h.expiry.Set(key, now.Add(ttl))
	h.active.Store(true)
}

// Called under scheduler.mu before rotation or startup sampling. Reapply
// normal failover policy with only the proven failed destination excluded.
// A missing or ineligible peer must never prevent a normal primary attempt.
func (s *scheduler) targetPeer(target string) (Adapter, bool) {
	if s.explicit || len(s.adapters) != 2 || len(s.targets.entries) == 0 {
		return Adapter{}, false
	}
	key := literalEndpoint(target)
	s.targets.prune(s.health.now())
	entry := s.targets.entries[key]
	if !entry.confirmed {
		return Adapter{}, false
	}
	pool := s.candidatesLocked(map[string]struct{}{entry.failed.name: {}}, "")
	if len(pool) != 1 || performanceKey(pool[0]) != entry.peer {
		return Adapter{}, false
	}
	a := pool[0]
	network := "tcp4"
	if key.Addr().Is6() {
		network = "tcp6"
	}
	h := s.health
	h.mu.Lock()
	ready := h.peerReadyLocked(a, network, h.now())
	h.mu.Unlock()
	if !adapterSupportsNetwork(a, network) || !ready {
		return Adapter{}, false
	}
	return a, true
}

func (h *healthTable) peerReadyLocked(a Adapter, network string, now time.Time) bool {
	state := h.adapters[a.Name]
	family := h.families[familyHealthKey{performanceKey(a), networkFamily(network)}]
	return state != nil && !state.cooldownUntil.After(now) && family != nil && !family.binding.CooldownUntil.After(now) && !family.until.After(now)
}
