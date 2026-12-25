package proxy

import "testing"

// One request per caller, all arriving before the first payload. No socket is
// opened until the scheduler returns a lease.
func TestElasticConcurrentStart(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rates    [2]int
		wantFast int
	}{
		{"first-fast", [2]int{8, 1}, 5},
		{"second-fast", [2]int{1, 8}, 5},
		{"equal", [2]int{8, 8}, 4},
		{"silent", [2]int{0, 0}, 4},
		{"saturated", [2]int{8, 1}, 4},
		{"blocked", [2]int{8, 1}, 4},
		{"new-stream-idle", [2]int{8, 1}, 4},
		{"small-dip", [2]int{100, 4}, 5},
		{"both-decline", [2]int{100, 4}, 4},
		{"dip-expensive-peer", [2]int{100, 40}, 4},
		{"dip-weak-trial", [2]int{100, 4}, 4},
		{"large-dip", [2]int{100, 4}, 4},
		{"verified-spare", [2]int{8, 1}, 5},
		{"verified-full", [2]int{8, 1}, 4},
		{"partial-first", [2]int{8, 1}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, now := startupFixture()
			if tc.name == "verified-spare" || tc.name == "verified-full" || tc.name == "partial-first" {
				mbps := 480
				if tc.name != "verified-spare" {
					mbps = 240
				}
				s.links = map[string]*policyLink{
					"fast": {rule: LinkRule{Role: "always", ReferenceMbps: mbps}},
					"slow": {rule: LinkRule{Role: "always", ReferenceMbps: 8}},
				}
			}
			const endpoint = "files.example:443"
			const n = 8
			var requests [n]tcpArrival
			var leases [n]*performanceLease
			counts := [2]int{}
			start := *now
			for now.Sub(start) <= startupBudget {
				for i := range requests {
					if leases[i] != nil {
						continue
					}
					requests[i].endpoint = endpoint
					a, l, ok := s.tcpAttempt(&requests[i], nil, "files.example")
					if !ok {
						if requests[i].wait <= 0 || l != nil {
							t.Fatal("invalid wait")
						}
						continue
					}
					leases[i] = l
					l.attach()
					t.Cleanup(l.finish)
					idx := 0
					if a.Name == s.adapters[1].Name {
						idx = 1
					}
					counts[idx]++
				}
				if *now == start && counts[0]+counts[1] < n-3 {
					t.Fatal("too many dials waiting for the first measurements")
				}
				if counts[0]+counts[1] == n {
					break
				}
				for _, l := range leases {
					if l == nil {
						continue
					}
					idx := 0
					if l.link == p.link(s.adapters[1]) {
						idx = 1
					}
					rate := tc.rates[idx]
					if tc.name == "partial-first" && *now == start && idx == 0 {
						rate = 6
					}
					if b := p.allocation.burst; b != nil && b.trial != nil {
						switch tc.name {
						case "saturated":
							if idx == 0 {
								rate = 6
							}
						case "blocked":
							if l == b.trial {
								l.link.blocked.Add(int64(startupWindow))
							}
						case "new-stream-idle":
							if l == b.trial {
								rate = 0
							}
						case "small-dip", "both-decline", "dip-expensive-peer", "dip-weak-trial", "large-dip":
							if idx == 0 {
								rate = 92
								if l == b.trial && tc.name != "both-decline" {
									rate = 98
								} else if tc.name == "large-dip" {
									rate = 89
								}
								if tc.name == "dip-weak-trial" && l == b.trial {
									rate = 70
								}
							}
						}
					}
					l.bytes.Add(uint64(rate) * uint64(startupWindow.Microseconds()))
				}
				*now = now.Add(startupWindow)
			}
			t.Logf("slots=%v, elapsed=%v, decisions=%d", counts, now.Sub(start), p.decisions)
			fast := 0
			if tc.rates[1] > tc.rates[0] {
				fast = 1
			}
			if counts[fast] != tc.wantFast || counts[1-fast] != n-tc.wantFast || p.decisions != n || now.Sub(start) > startupBudget {
				t.Fatalf("unexpected burst allocation %v", counts)
			}
		})
	}
}
