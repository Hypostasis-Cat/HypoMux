package proxy

import (
	"net"
	"testing"
	"time"
)

// A third link with insufficient samples must not send new traffic back to
// a failed first link. The provisional route must never train hold-down.
func TestGameNewFlowEvidence(t *testing.T) {
	for _, tc := range []string{"unknown", "partial", "reference-conflict", "dual-reference", "ipv6", "two-peers",
		"one-reference", "never-replied", "stale", "no-peer", "recovered", "recent-target", "both-targets-dead",
		"excluded", "single", "nat64-only", "quota", "rebind"} {
		t.Run(tc, func(t *testing.T) {
			_, links, clock := latencyFixture()
			a, b := links[0], links[1]
			c := Adapter{Name: "c", SourceIP: "127.0.0.3", Weight: 1}
			refs := latencyReferences
			host := "192.0.2.44"
			if tc == "ipv6" {
				a.SourceIPv6, b.SourceIPv6, c.SourceIPv6 = "2001:db8::1", "2001:db8::2", "2001:db8::3"
				host, refs = "2001:db8::5", latencyReferencesIPv6
			}
			if tc == "nat64-only" {
				// An IPv6-only adapter can still be a normal dial candidate,
				// but cannot supply direct IPv4 comparison evidence.
				b.SourceIP, b.SourceIPv6 = "", "2001:db8::2"
			}
			cfg := Config{Strategy: StrategyElastic, Adapters: []Adapter{a, c, b}, Local: LocalPolicy{GameMode: true}}
			if tc == "two-peers" {
				// Unmeasured C still prevents a complete comparison.
				cfg.Adapters = append(cfg.Adapters, Adapter{Name: "d", SourceIP: "127.0.0.4", Weight: 1})
			}
			if tc == "quota" {
				cfg.Local.Links = map[string]LinkRule{"b": {Role: "always", Daily: 1}}
			}
			srv, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			s, p := srv.scheduler, srv.scheduler.game
			p.now = func() time.Time { return *clock }
			var skip map[string]struct{}
			want, why := a.Name, "learning-stable-fallback"
			if tc == "dual-reference" || tc == "one-reference" || tc == "recent-target" || tc == "both-targets-dead" {
				for i, r := range refs {
					if i == 1 && tc == "one-reference" {
						break
					}
					samples(p, a, r, 7, 3)
					samples(p, a, r, -1, 3)
					samples(p, b, r, 20, 3)
				}
				if tc == "dual-reference" {
					want, why = b.Name, "reference-estimate"
				}
				if tc == "recent-target" {
					samples(p, a, host, 6, 3)
				}
				if tc == "both-targets-dead" {
					for _, link := range []Adapter{a, b} {
						samples(p, link, host, 6, 3)
						samples(p, link, host, -1, 3)
					}
				}
			} else {
				if tc != "never-replied" {
					samples(p, a, host, 8, 3)
				}
				if tc != "no-peer" {
					samples(p, b, host, 16, 3)
				}
				if tc == "stale" {
					*clock = clock.Add(4 * time.Second)
				}
				samples(p, a, host, -1, 3)
				switch tc {
				case "unknown", "partial", "reference-conflict", "ipv6", "two-peers":
					want, why = b.Name, "target-icmp"
					if tc == "partial" {
						samples(p, c, host, 1, 2)
					}
					if tc == "two-peers" {
						samples(p, cfg.Adapters[3], host, 42, 3)
					}
					if tc == "reference-conflict" || tc == "ipv6" {
						for _, r := range refs {
							samples(p, a, r, 6, 3)
							samples(p, c, r, 28, 3)
							samples(p, b, r, 60, 3)
						}
					}
				case "recovered":
					samples(p, a, host, 8, 1)
				case "excluded":
					skip = map[string]struct{}{b.Name: {}}
				case "single":
					skip = map[string]struct{}{b.Name: {}, c.Name: {}}
				case "quota":
					srv.registry.adapters[b.Name].bytesDown.Store(1 << 20)
				case "rebind":
					newCfg := s.snapshot()
					newCfg.Adapters[2].SourceIP = "127.0.0.9"
					s.update(newCfg)
				}
			}
			dst := net.JoinHostPort(host, "27015")
			got, lease, reason, ok := s.routeUDP(skip, dst, 27015)
			if !ok || lease != nil || got.Name != want || reason != why {
				t.Fatalf("got %s/%s, want %s/%s", got.Name, reason, want, why)
			}
			if len(p.reasons) != 1 || p.reasons[why] != 1 {
				t.Fatalf("duplicate decision: %v", p.reasons)
			}
			if why == "target-icmp" {
				if len(p.choices) != 1 || p.choices[host].binding != performanceKey(b) {
					t.Fatalf("provisional reference polluted hold-down: %v", p.choices)
				}
			}
			if tc == "unknown" {
				if chosen, _ := p.pick(cfg.Adapters, dst); chosen.Name != a.Name {
					t.Fatal("global ranking changed")
				}
			}
		})
	}
}
