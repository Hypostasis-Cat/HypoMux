package proxy

import (
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/diagnostic"
)

func gameFixture(t *testing.T, policy LocalPolicy) (*Server, []Adapter) {
	t.Helper()
	_, links, _ := latencyFixture()
	server, err := New(Config{
		Strategy: StrategyElastic, Adapters: links, Local: policy,
		Channels: []Channel{
			{Name: ChannelAggregation, AdapterNames: []string{"a", "b"}},
			{Name: ChannelEthernet, AdapterNames: []string{"a"}},
			{Name: ChannelWiFi, AdapterNames: []string{"b"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	server.scheduler.latency.probe = func(context.Context, diagnostic.Config) diagnostic.Result {
		return diagnostic.Result{}
	}
	return server, server.scheduler.adapterPool()
}

func TestGameModeIsolatedFromBulkScheduling(t *testing.T) {
	server, links := gameFixture(t, LocalPolicy{GameMode: true})
	base, _ := gameFixture(t, LocalPolicy{})
	s := server.scheduler
	const dst = "192.0.2.9:27015"
	if base.scheduler.udpLatency(27015) != nil || base.scheduler.performanceSnapshot().GameMode {
		t.Fatal("game mode must be opt-in")
	}
	for _, channel := range []string{ChannelEthernet, ChannelWiFi} {
		if server.schedulers[channel].udpLatency(27015) != nil {
			t.Fatal("game mode on pinned route")
		}
	}
	if s.udpLatency(53) != nil || s.udpLatency(443) != nil || s.udpLatency(27015) == nil {
		t.Fatal("incorrect port policy")
	}
	for i, a := range links {
		samples(s.latency, a, "192.0.2.9", 80-i*70, 3)
	}
	for _, strategy := range []string{StrategyElastic, StrategyAdaptive, StrategyWeighted, StrategyRoundRobin} {
		cfg := SchedulingConfig{Adapters: links, Strategy: strategy, Weighted: strategy == StrategyWeighted}
		s.update(cfg)
		base.scheduler.update(cfg)
		for i := range 12 {
			a, l, reason, ok := s.routeUDP(nil, dst, 27015)
			if !ok || a.Name != "b" || l != nil || reason != "target-icmp" {
				t.Fatal(strategy, a.Name, reason)
			}
			var want, got Adapter
			var first, second *performanceLease
			switch i % 3 {
			case 0:
				want, first, _ = base.scheduler.acquireTCP(nil, "", dst)
				got, second, _ = s.acquireTCP(nil, "", dst)
			case 1:
				want, first, _ = base.scheduler.acquireUDP(nil, "192.0.2.9:443")
				got, second, reason, _ = s.routeUDP(nil, "192.0.2.9:443", 443)
			case 2:
				want, first, _ = base.scheduler.acquireUDP(nil, "192.0.2.9:53")
				got, second, reason, _ = s.routeUDP(nil, "192.0.2.9:53", 53)
			}
			if want.Name != got.Name || first == nil || second == nil || i%3 != 0 && reason != "" {
				t.Fatal("bulk route changed", i, strategy, want, got)
			}
			first.finish()
			second.finish()
		}
		if s.udpPerformance.decisions != base.udpPerformance.decisions || s.performance.decisions != base.performance.decisions {
			t.Fatal("game traffic trained bulk allocator")
		}
	}
	view := s.performanceSnapshot()
	if !view.GameMode || view.Strategy != StrategyRoundRobin || len(view.Latency) != 0 {
		t.Fatal("mixed telemetry", view)
	}
	s.update(SchedulingConfig{Adapters: links, Strategy: StrategyLatency})
	if s.udpLatency(443) == nil || s.latencyWatch.Load() == nil {
		t.Fatal("lost global latency strategy")
	}
	s.update(SchedulingConfig{Adapters: links, Strategy: StrategyElastic})
	if s.udpLatency(443) != nil || s.latencyWatch.Load() != nil || s.udpLatency(27015) == nil {
		t.Fatal("latency policy leaked after update")
	}
}

func TestGameModeRespectsStandbyAndQuota(t *testing.T) {
	for _, role := range []string{"backup", "busy"} {
		server, links := gameFixture(t, LocalPolicy{GameMode: true, Links: map[string]LinkRule{
			"a": {Role: "always"}, "b": {Role: role, Daily: 1},
		}})
		s := server.scheduler
		samples(s.latency, links[0], latencyReferences[0], 60, 3)
		samples(s.latency, links[1], latencyReferences[0], 10, 3)
		check := func(skip map[string]struct{}, name string) {
			t.Helper()
			a, lease, _, ok := s.routeUDP(skip, "192.0.2.1:3478", 3478)
			if ok != (name != "") || a.Name != name || lease != nil {
				t.Fatal(role, a.Name, ok, name)
			}
		}
		check(nil, "a")
		excluded := map[string]struct{}{"a": {}}
		check(excluded, "b")
		server.registry.adapters["b"].bytesDown.Store(1 << 20)
		check(excluded, "")
		check(nil, "a")
	}
}

func TestGameModeProbeScopeAndFailure(t *testing.T) {
	server, links := gameFixture(t, LocalPolicy{GameMode: true})
	s := server.scheduler
	s.watchLatency("192.0.2.1:443")
	dst := netip.MustParseAddrPort("192.0.2.2:27015")
	s.udpLatency(dst.Port()).watchAddr(dst.Addr())
	p := s.latency
	p.probe = func(_ context.Context, c diagnostic.Config) diagnostic.Result {
		if c.TargetIP == "192.0.2.1" {
			t.Error("TCP target probed")
		}
		return diagnostic.Result{Sent: 1, Received: 1, AvgLatencyMS: 20}
	}
	for range 3 {
		p.round(t.Context(), s)
	}
	if len(p.targets) != 1 || len(p.values) != 6 {
		t.Fatal(p.targets, p.values)
	}
	host := dst.Addr().String()
	samples(p, links[0], host, -1, 3)
	if !s.latencyFailover(links[0], dst, host) || s.latencyFailover(links[0], netip.AddrPortFrom(dst.Addr(), 443), host) {
		t.Fatal("UDP failover not scoped to opted-in traffic")
	}
}

func TestGameModeRealUDPBindingAndAccounting(t *testing.T) {
	dst, packets, stop := startUDPEchoServer(t)
	defer stop()
	server, links := gameFixture(t, LocalPolicy{GameMode: true})
	s := server.scheduler
	ep, err := server.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer stopServer(t, server)
	control, relay := startUDPAssociation(t, ep.Channels[ChannelAggregation], 0)
	defer control.Close()
	client := listenUDPClient(t)
	defer client.Close()
	samples(s.latency, links[0], latencyReferences[0], 70, 3)
	samples(s.latency, links[1], latencyReferences[0], 10, 3)
	for i := range 10 {
		if i == 1 {
			// Better destination samples on a different NIC cannot move an open flow.
			samples(s.latency, links[0], latencyHost(dst), 5, 3)
			samples(s.latency, links[1], latencyHost(dst), 90, 3)
		}
		sendSOCKSUDP(t, client, relay, dst, []byte("voice"))
		if string(readSOCKSUDP(t, client)) != "voice" {
			t.Fatal("echo lost")
		}
	}
	view := server.Snapshot(false)
	if !view.Scheduling.GameMode || len(view.Adapters) != 2 || view.Adapters[0].GameUDP != nil || view.Adapters[1].GameUDP == nil ||
		*view.Adapters[1].GameUDP != (GameActivity{Reference: 1}) || view.Adapters[1].BytesUp != 50 || packets.Load() != 10 {
		t.Fatalf("bad link, probe provenance or metering: %+v", view.Adapters)
	}
	control.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		v := server.Snapshot(false)
		if v.Adapters[1].GameUDP == nil && v.Total.BytesDown == 50 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("stale game flow", v.Adapters)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestGameModeIPv6SelectionAndRecovery(t *testing.T) {
	_, links, _ := latencyFixture()
	for i := range links {
		links[i].SourceIPv6 = []string{"2001:db8::1", "2001:db8::2"}[i]
	}
	server, err := New(Config{Adapters: links, Strategy: StrategyElastic, Local: LocalPolicy{GameMode: true}})
	if err != nil {
		t.Fatal(err)
	}
	s := server.scheduler
	dst := netip.MustParseAddrPort("[2001:db8::a]:27015")
	host := dst.Addr().String()
	for i, link := range links {
		samples(s.game, link, latencyReferences[0], 10+70*i, 3)
		samples(s.game, link, latencyReferencesIPv6[0], 80-70*i, 3)
	}
	check := func(name, source string) {
		t.Helper()
		a, lease, why, ok := s.routeUDP(nil, dst.String(), dst.Port())
		if !ok || a.Name != name || why != source || lease != nil {
			t.Fatal(a, why, ok)
		}
	}
	check("b", "reference-estimate")
	samples(s.game, links[0], host, 8, 3)
	samples(s.game, links[1], host, 24, 3)
	check("a", "target-icmp")
	samples(s.game, links[0], host, -1, 3)
	if !s.latencyFailover(links[0], dst, host) {
		t.Fatal("missing IPv6 failover")
	}
	check("b", "target-icmp")
}

// Keep exercising the SOCKS IPv6 header and source binding even on hosts
// where the OS blocks ::1. Only the upstream socket is replaced.
func TestGameModeIPv6SOCKSWithSimulatedUpstream(t *testing.T) {
	links := []Adapter{{Name: "v4", SourceIP: "127.0.0.1"}, {Name: "v6", SourceIPv6: "2001:db8::1"}}
	server, err := New(Config{Adapters: links, Strategy: StrategyElastic, Local: LocalPolicy{GameMode: true}})
	if err != nil {
		t.Fatal(err)
	}
	dst := netip.MustParseAddrPort("[2001:db8::2]:27015")
	p := server.scheduler.latency
	p.probe = func(context.Context, diagnostic.Config) diagnostic.Result { return diagnostic.Result{} }
	p.watchAddr(dst.Addr())
	samples(p, links[1], dst.Addr().String(), 11, 3)
	server.dialUDP = func(ctx context.Context, d *net.Dialer, target string) (net.Conn, error) {
		if target != dst.String() || d.LocalAddr.(*net.UDPAddr).IP.String() != links[1].SourceIPv6 {
			t.Errorf("wrong IPv6 binding %s -> %s", d.LocalAddr, target)
		}
		client, remote := net.Pipe()
		go func() {
			defer remote.Close()
			_, _ = io.Copy(remote, remote)
		}()
		return client, nil
	}
	ep, err := server.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer stopServer(t, server)
	control, relay := startUDPAssociation(t, ep.SOCKS, 0)
	defer control.Close()
	client := listenUDPClient(t)
	defer client.Close()
	var wire [64]byte
	for i := range 8 {
		sendSOCKSUDP(t, client, relay, dst.String(), []byte{byte(i)})
		client.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _, err := client.ReadFromUDP(wire[:])
		if err != nil {
			t.Fatal(err)
		}
		reply, ok := parseSOCKSUDPPacket(wire[:n])
		if !ok || reply.addr != dst || len(reply.payload) != 1 || reply.payload[0] != byte(i) {
			t.Fatal("bad IPv6 SOCKS response", reply)
		}
	}
	v := server.Snapshot(false)
	if v.Adapters[0].GameUDP != nil || v.Adapters[1].GameUDP == nil || v.Adapters[1].GameUDP.Target != 1 {
		t.Fatal("wrong game route", v.Adapters)
	}
}

func TestGameModeIPv6RealUDP(t *testing.T) {
	requireIPv6Loopback(t, "udp6")
	dst, packets, stop := startUDPEchoServerIPv6(t)
	defer stop()
	links := []Adapter{{Name: "v4", SourceIP: "127.0.0.1"}, {Name: "v6", SourceIPv6: "::1"}}
	server, err := New(Config{Adapters: links, Strategy: StrategyElastic, Local: LocalPolicy{GameMode: true}})
	if err != nil {
		t.Fatal(err)
	}
	p := server.scheduler.latency
	p.probe = func(context.Context, diagnostic.Config) diagnostic.Result { return diagnostic.Result{} }
	p.watch(dst)
	samples(p, links[1], "::1", 10, 3)
	ep, err := server.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer stopServer(t, server)
	control, relay := startUDPAssociation(t, ep.SOCKS, 0)
	defer control.Close()
	client := listenUDPClient(t)
	defer client.Close()
	for range 8 {
		sendSOCKSUDP(t, client, relay, dst, []byte("v6"))
		if string(readSOCKSUDP(t, client)) != "v6" {
			t.Fatal("IPv6 echo lost")
		}
	}
	v := server.Snapshot(false)
	if packets.Load() != 8 || v.Adapters[0].GameUDP != nil || v.Adapters[1].GameUDP == nil || v.Adapters[1].GameUDP.Target != 1 {
		t.Fatal("IPv6 flow was lost or rebound", v.Adapters)
	}
}
