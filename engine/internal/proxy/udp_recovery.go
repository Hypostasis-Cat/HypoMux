package proxy

import (
	"net/netip"
	"time"
)

func (s *scheduler) watchUDP(dst netip.AddrPort) {
	if p := s.udpLatency(dst.Port()); p != nil {
		p.watchTarget(dst.Addr(), s.gameUDP(dst.Port()))
	}
}

func (f *udpFlow) silent() bool {
	return time.Since(time.Unix(0, f.lastReply.Load())) >= 3*time.Second
}

// A recovery is not a new unconstrained flow. Intersect the currently
// eligible pool with the bindings that actually proved a comparative failure.
// After dialing, check the exact binding again without booking a second lease.
func (s *scheduler) recoveryUDP(old *udpFlow, network string, excluded map[string]struct{}, confirm *Adapter) (Adapter, *performanceLease, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.udpLatency(old.addr.Port())
	if table == nil || !old.silent() {
		return Adapter{}, nil, "", false
	}
	if _, err := s.excludeUnavailable(s.adapters, excluded, network, old.adapter.Name); err != nil {
		return Adapter{}, nil, "", false
	}
	candidates := s.candidatesLocked(excluded, "")
	peer, reason, ok := table.recoveryPeer(candidates, old, network, confirm)
	if !ok {
		return Adapter{}, nil, "", false
	}
	if s.gameUDP(old.addr.Port()) {
		return peer, nil, reason, true
	}
	// The global latency strategy still meters replies through its UDP lease.
	var lease *performanceLease
	if confirm == nil && s.udpPerformance != nil {
		_, lease = s.udpPerformance.acquire(nil, false, peer)
	}
	return peer, lease, "", true
}

// Both callers hold the scheduler and probe locks. Filter only the scheduler's
// scratch slice. A target comparison beats a reference-only comparison,
// regardless of pool order or a faster public reference.
func (p *latencyTable) verifiedPeersLocked(candidates []Adapter, current Adapter, host, network string, now time.Time) ([]Adapter, bool) {
	verified := candidates[:0]
	direct := false
	for _, a := range candidates {
		if a.Name == current.Name || !adapterSupportsNetwork(a, network) {
			continue
		}
		switch p.recoveryEvidenceLocked(current, a, host, now) {
		case "target-icmp":
			if !direct {
				verified = verified[:0]
				direct = true
			}
		case "reference-estimate":
			if direct {
				continue
			}
		default:
			continue
		}
		verified = append(verified, a)
	}
	return verified, direct
}

func (p *latencyTable) recoveryPeer(candidates []Adapter, old *udpFlow, network string, confirm *Adapter) (Adapter, string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	verified, direct := p.verifiedPeersLocked(candidates, old.adapter, old.host, network, now)
	if len(verified) == 0 {
		return Adapter{}, "", false
	}
	host, reason := "", "reference-estimate"
	if direct {
		host, reason = old.host, "target-icmp"
	}
	if confirm != nil {
		for _, a := range verified {
			if performanceKey(a) == performanceKey(*confirm) {
				return a, reason, true
			}
		}
		return Adapter{}, "", false
	}
	refs := latencyReferences
	if old.addr.Addr().Is6() {
		refs = latencyReferencesIPv6
	}
	a, source := p.rankLocked(verified, host, refs, now)
	return a, p.commitChoiceLocked(a, source, host, now), true
}
