package proxy

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestIPv6HealthFailureDoesNotPoisonIPv4OrNewAddress(t *testing.T) {
	a := Adapter{Name: "dual", SourceIP: "192.0.2.1", SourceIPv6: "2001:db8::1", IfIndex: 7, IPv6IfIndex: 8}
	h := newHealthTable([]Adapter{a})
	h.recordFamily(a, "tcp6", false)
	if h.familyAvailable(a, "udp6") || !h.familyAvailable(a, "tcp4") {
		t.Fatal("address-family health was not isolated")
	}
	global, _ := h.snapshot()
	if global[a.Name].State != "healthy" {
		t.Fatal("IPv6 fault poisoned whole adapter")
	}
	old := a
	a.SourceIPv6 = "2001:db8::2"
	s := newScheduler([]Adapter{old}, false, h)
	s.update(SchedulingConfig{Adapters: []Adapter{a}})
	h.retainPaths([]Adapter{a})
	if !h.familyAvailable(a, "tcp6") {
		t.Fatal("new IPv6 address inherited stale fault")
	}
	h.recordFamily(a, "tcp6", true)
	h.recordFamily(old, "tcp6", false)
	if len(h.families) != 2 || h.families[familyHealthKey{performanceKey(old), "ipv6"}] != nil {
		t.Fatal("renumbered binding was not retired")
	}
	if got := h.familySnapshot(a, "udp6"); got.State != "healthy" || got.Successes != 1 {
		t.Fatalf("recovery=%+v", got)
	}
}

func TestFamilyCooldownExpiresAndTelemetrySurvivesIPv4Success(t *testing.T) {
	a := Adapter{Name: "dual", SourceIP: "192.0.2.1", SourceIPv6: "2001:db8::1"}
	h := newHealthTable([]Adapter{a})
	now := time.Now()
	h.now = func() time.Time { return now }
	h.recordFamily(a, "udp6", false)
	h.recordFamily(a, "tcp4", true)
	if h.familySnapshot(a, "tcp6").State != "cooldown" {
		t.Fatal("IPv4 success cleared IPv6 failure")
	}
	now = now.Add(3 * time.Second)
	if !h.familyAvailable(a, "udp6") {
		t.Fatal("expired IPv6 cooldown blocked recovery")
	}
}

func TestLiteralFamilyCooldownPrefersHealthyNICAndAllowsRecovery(t *testing.T) {
	a := []Adapter{{Name: "a", SourceIPv6: "2001:db8::1"}, {Name: "b", SourceIPv6: "2001:db8::2"}}
	h := newHealthTable(a)
	if h.familySnapshot(a[0], "tcp6").State != "unknown" {
		t.Fatal("unmeasured family was reported healthy")
	}
	h.recordFamily(a[0], "tcp6", false)
	excluded := map[string]struct{}{}
	excludeCoolingFamilies(a, excluded, h, "tcp4")
	if _, ok := excluded["a"]; !ok {
		t.Fatal("NAT64 selected a cooling IPv6 family")
	}
	h.recordFamily(a[1], "udp6", false)
	excluded = map[string]struct{}{}
	excludeCoolingFamilies(a, excluded, h, "udp6")
	if len(excluded) != 0 {
		t.Fatal("all cooling families blocked recovery")
	}
}

func TestFamilyCooldownAllowsRecoveryWhenOtherLinkIsOverQuota(t *testing.T) {
	for _, network := range []string{"tcp4", "tcp6", "udp4", "udp6"} {
		t.Run(network, func(t *testing.T) {
			spent := Adapter{Name: "spent", SourceIP: "127.0.0.1", SourceIPv6: "2001:db8::1"}
			probe := Adapter{Name: "probe", SourceIP: "127.0.0.2", SourceIPv6: "2001:db8::2"}
			s, err := New(Config{
				Adapters: []Adapter{spent, probe},
				Local:    LocalPolicy{Links: map[string]LinkRule{spent.Name: {Role: "always", Daily: 1}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			s.ctx = t.Context()
			now := time.Now()
			s.health.now = func() time.Time { return now }
			s.registry.adapters[spent.Name].bytesDown.Store(1 << 20)
			s.health.recordFamily(probe, network, false)

			dst, source := "192.0.2.7:443", probe.SourceIP
			if networkFamily(network) == "ipv6" {
				dst, source = "[2001:db8::7]:443", probe.SourceIPv6
			}
			calls := 0
			dial := func(_ context.Context, d *net.Dialer, target string) (net.Conn, error) {
				calls++
				if d.LocalAddr.String() != net.JoinHostPort(source, "0") || target != dst {
					t.Fatalf("unexpected dial from %v to %s", d.LocalAddr, target)
				}
				conn, peer := net.Pipe()
				peer.Close()
				return &udpHotPathConn{Conn: conn}, nil
			}
			if network == "tcp4" || network == "tcp6" {
				s.dialTCP = dial
				conn, _, err := s.dialUpstream(t.Context(), dst, s.scheduler, true, false)
				if err != nil {
					t.Fatal(err)
				}
				conn.Close()
			} else {
				s.dialUDP = dial
				assoc := udpAssociation{server: s, scheduler: s.scheduler, channel: ChannelAggregation}
				flow, err := assoc.createFlow(netip.MustParseAddrPort("127.0.0.1:8888"), netip.MustParseAddrPort(dst), []byte("test"), nil)
				if err != nil {
					t.Fatal(err)
				}
				flow.close()
			}
			if calls != 1 || !s.health.familyAvailable(probe, network) {
				t.Fatalf("expected a single successful recovery probe, got %d dials", calls)
			}
		})
	}
}
