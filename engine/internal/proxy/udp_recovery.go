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
	excludeCoolingFamilies(s.adapters, excluded, s.health, network)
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

// candidates is scheduler scratch space. Use one snapshot of the probes for
// both qualification and ranking. A target comparison beats a reference-only
// comparison, regardless of pool order or a faster public reference.
func (p *latencyTable) recoveryPeer(candidates []Adapter, old *udpFlow, network string, confirm *Adapter) (Adapter, string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	verified := candidates[:0]
	direct := false
	for _, a := range candidates {
		if a.Name == old.adapter.Name || !adapterSupportsNetwork(a, network) {
			continue
		}
		switch p.recoveryEvidenceLocked(old.adapter, a, old.host, now) {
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
	a, reason := p.pickLocked(verified, host, refs, now)
	return a, reason, true
}
