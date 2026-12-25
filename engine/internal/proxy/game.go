package proxy

import "sync/atomic"

// This is a port policy, not application detection. Keep DNS and common
// HTTP/3 downloads under the user's normal scheduling and failover rules.
func (s *scheduler) gameUDP(port uint16) bool {
	return s.game != nil && port != 0 && port != 53 && port != 443
}

func (s *scheduler) udpLatency(port uint16) *latencyTable {
	if s.gameUDP(port) {
		return s.game
	}
	return s.latencyWatch.Load()
}

// Never reserve a throughput slot, rotate the download pool, or feed
// interactive replies into its rate estimates. The registry still accounts
// for every byte. A retry goes through the same policy and health filters.
func (s *scheduler) routeUDP(excluded map[string]struct{}, target string, port uint16) (Adapter, *performanceLease, string, bool) {
	if !s.gameUDP(port) {
		a, lease, ok := s.acquireUDP(excluded, target)
		return a, lease, "", ok
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	candidates := s.candidatesLocked(excluded, "")
	if len(candidates) == 0 {
		return Adapter{}, nil, "", false
	}
	a, reason := s.game.pickTarget(candidates, target, true)
	return a, nil, reason, true
}

// Each open flow retains its original selection reason until it closes.
// No destination or process identifiers are added to these counters.
type GameActivity struct {
	Target    int64 `json:"target"`
	Reference int64 `json:"reference"`
	Fallback  int64 `json:"fallback"`
}

func (a *adapterCounters) trackGame(reason string) *atomic.Int64 {
	var count *atomic.Int64
	switch reason {
	case "target-icmp":
		count = &a.gameTarget
	case "reference-estimate":
		count = &a.gameReference
	case "learning-stable-fallback":
		count = &a.gameFallback
	default:
		return nil
	}
	count.Add(1)
	return count
}

func (a *adapterCounters) gameActivity() *GameActivity {
	v := GameActivity{a.gameTarget.Load(), a.gameReference.Load(), a.gameFallback.Load()}
	if v == (GameActivity{}) {
		return nil
	}
	return &v
}
