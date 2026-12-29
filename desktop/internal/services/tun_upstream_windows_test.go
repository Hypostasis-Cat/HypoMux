//go:build windows

package services

import (
	"encoding/json"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/usersecret"
)

func TestUpstreamPinnedTUNConfig(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	local := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("a", 24), Name: "local", Address: "127.0.0.1", Port: 7890, Protocol: "socks5", Process: "fixture-core.exe"}}
	lan := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("b", 24), Name: "office", Address: "192.168.1.10", Port: 8118, Protocol: "http", Username: "user"}}
	var err error
	lan.PasswordBlob, err = usersecret.Seal(lan.ProxySpec, "fixture-only")
	if err != nil {
		t.Fatal(err)
	}
	tcpOnly := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("c", 24), Name: "tcp", Address: "192.168.1.11", Port: 1080, Protocol: "socks5", TCPOnly: true}}
	viaTCP := "proxy_" + tcpOnly.ID + "_nic_b"
	viaLocal := "proxy_" + local.ID + "_nic_a"
	viaLAN := "proxy_" + lan.ID + "_nic_b"
	viaOther := "proxy_" + lan.ID + "_aggregation"
	rules, err := routing.NormalizeStrict([]routing.Rule{
		{MatchType: "process", Value: "enterprise.exe", Outbound: viaLocal},
		{MatchType: "domain", Value: "example.org", Outbound: viaLAN},
		{MatchType: "domain", Value: "tcp.test", Outbound: viaTCP},
		{MatchType: "ip", Value: "192.0.2.1", Outbound: viaOther},
		{MatchType: "ip", Value: "2001:db8::/32", Outbound: viaLAN},
	})
	if err != nil {
		t.Fatal(err)
	}
	eps := map[string]string{"aggregation": "127.0.0.1:43501", "nic_a": "127.0.0.1:43502", "nic_b": "127.0.0.1:43503"}
	// Avoid relying on whatever local proxies the developer happens to run.
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	local.Port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	options := tunConfigOptions{DNSPolicy: "system", IPv4Address: "172.23.101.1/30", Proxies: []routing.ProxyServer{local, lan, tcpOnly}}
	exe, path, _, err := writeSingBoxConfigWithOptions(eps, AdapterView{}, dnsResolveResult{}, rules, normalizedCompatibilityPlan(nil, nil), true, options)
	if err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(exe, "check", "-c", path).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, output)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		Outbounds []map[string]any `json:"outbounds"`
		Route     struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err = json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, o := range c.Outbounds {
		out[o["tag"].(string)] = o
	}
	if out[viaLAN]["detour"] != "nic_b" || out[viaLAN]["type"] != "http" || out[viaLAN]["password"] != "fixture-only" || out[viaOther]["detour"] != "aggregation" {
		t.Fatal("missing LAN binding or credential")
	}
	if out[viaLocal]["detour"] != nil || out[viaLocal]["type"] != "socks" || out[viaLocal]["network"] != nil || out[viaTCP]["network"] != "tcp" {
		t.Fatal("wrong loopback handling")
	}
	pin, routed := -1, 0
	for i, r := range c.Route.Rules {
		if r["outbound"] == "nic_a" && r["process_name"] != nil {
			pin = i
		}
		tag, _ := r["outbound"].(string)
		if routing.ProxyID(tag) == "" {
			continue
		}
		routed++
		terms := r["rules"].([]any)
		transport := terms[len(terms)-1].(map[string]any)["network"]
		if pin < 0 || c.Route.Rules[i+1]["action"] != "reject" {
			t.Fatal("missing process pin or adjacent guard")
		}
		if tag == viaLocal {
			if !reflect.DeepEqual(transport, []any{"tcp", "udp"}) || r["udp_connect"] != true {
				t.Fatal("SOCKS5 should pin TCP and UDP to the selected proxy")
			}
		} else if transport != "tcp" || r["udp_connect"] != nil {
			t.Fatal("TCP-only proxy admitted UDP", tag)
		}
	}
	if routed != 5 {
		t.Fatal("missing scopes", routed)
	}
	if guard, err := (networkPlan{rules: rules}).remoteIPv6Guard(nil); err != nil || !guard {
		t.Fatal("IPv6 can bypass proxy")
	}
	if got := (tunConfigOptions{ProxyActive: true}).remoteDNSExclusions([]string{"192.0.2.1/32"}); len(got) != 0 {
		t.Fatal("DNS bootstrap excludes guarded IPv4")
	}
}

func TestUpstreamAutomaticProcessAndConflict(t *testing.T) {
	local := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("a", 24), Name: "a", Address: "127.0.0.1", Port: 7890, Protocol: "socks5"}}
	other := local
	other.ID = strings.Repeat("b", 24)
	other.Name = "b"
	other.Port++
	opts := tunConfigOptions{Proxies: []routing.ProxyServer{local, other}}
	rules := []routing.Rule{{MatchType: "domain", Value: "example.com", Outbound: "proxy_" + local.ID + "_nic_a"}, {MatchType: "ip", Value: "192.0.2.1/32", Outbound: "proxy_" + other.ID + "_nic_b"}}
	eps := map[string]string{"nic_a": "127.0.0.1:41001", "nic_b": "127.0.0.1:41002"}
	owner := func(_ netip.AddrPort) string { return "Mihomo.exe" }
	if _, err := opts.upstreamOutbounds(rules, eps, owner); err == nil {
		t.Fatal("accepted conflicting process exits")
	}
	if _, err := opts.upstreamOutbounds(rules[:1], eps, func(netip.AddrPort) string { return "" }); err == nil {
		t.Fatal("failed open without owner")
	}
	plan, err := opts.upstreamOutbounds(rules[:1], eps, owner)
	if err != nil || len(plan.outbounds) != 1 || len(plan.processes) != 1 || plan.processes.routeRules()[0].(map[string]any)["outbound"] != "nic_a" {
		t.Fatal(err)
	}
	eps["nic_a"] = "127.0.0.1:7890"
	if _, err = opts.upstreamOutbounds(rules[:1], eps, owner); err == nil {
		t.Fatal("accepted Core loop")
	}
}

func TestUpstreamWindowsListener(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:0", "[::1]:0"} {
		t.Run(addr, func(t *testing.T) {
			l, err := net.Listen("tcp", addr)
			if err != nil {
				t.Skip(err)
			}
			defer l.Close()
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			if name := proxyListenerName(l.Addr().(*net.TCPAddr).AddrPort()); !strings.EqualFold(name, filepath.Base(exe)) {
				t.Fatalf("failed to identify local test listener, got %q", name)
			}
		})
	}
}

func TestUpstreamUDPGroupPinsControlAndDatagrams(t *testing.T) {
	lan := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("1", 24), Name: "office", Address: "192.168.1.10", Port: 1080, Protocol: "socks5"}}
	via := "proxy_" + lan.ID + "_aggregation"
	p := networkPlan{
		Plan: networkplan.Plan{Channels: []networkplan.Channel{{Name: "aggregation", Adapters: []string{"A", "B"}}}},
		bindings: []AdapterView{
			{ID: "a", Name: "A", Address: "10.0.0.2", IfIndex: 1, SourceIPv6: "fd01::1", IPv6IfIndex: 11},
			{ID: "b", Name: "B", Address: "192.168.1.2", IfIndex: 2, SourceIPv6: "fd00::2", IPv6IfIndex: 12},
			{ID: "c", Name: "C", Address: "192.168.1.3", IfIndex: 3},
		},
		rules: []routing.Rule{{MatchType: "ip", Value: "192.0.2.1/32", Outbound: via}},
	}
	routes := []networkRoute{
		{Connected: true, Prefix: netip.MustParsePrefix("0.0.0.0/0"), Metric: 1, InterfaceIndex: 1},
		{Connected: true, Prefix: netip.MustParsePrefix("192.168.1.0/24"), Metric: 5, InterfaceIndex: 2},
		{Connected: true, Prefix: netip.MustParsePrefix("192.168.1.10/32"), Metric: 1, InterfaceIndex: 3},
		{Connected: true, Prefix: netip.MustParsePrefix("fd00::/64"), Metric: 4, InterfaceIndex: 12},
		{Connected: true, Prefix: netip.MustParsePrefix("fd00::/64"), Metric: 10, InterfaceIndex: 11},
	}
	if got := proxyUDPChannel(netip.MustParseAddr("fd00::10"), p.Channels[0].Adapters, p.bindings, routes); got != "nic_b" {
		t.Fatal("did not use family-specific metric and interface index", got)
	}
	opts := tunConfigOptions{Proxies: []routing.ProxyServer{lan}}
	opts.ProxyUDPDetours = p.proxyUDPDetours(opts.Proxies, func() ([]networkRoute, error) { return routes, nil })
	if opts.ProxyUDPDetours[via] != "nic_b" {
		t.Fatal("did not prefer the on-link route inside the group", opts.ProxyUDPDetours)
	}
	eps := map[string]string{"aggregation": "127.0.0.1:40001", "nic_b": "127.0.0.1:40002"}
	plan, err := opts.upstreamOutbounds(p.rules, eps, nil)
	if err != nil || len(plan.outbounds) != 2 {
		t.Fatal("missing separate detours", err)
	}
	for _, raw := range plan.outbounds {
		out := raw.(map[string]any)
		if out["tag"] == via {
			if out["network"] != "tcp" || out["detour"] != "aggregation" {
				t.Fatal("ordinary TCP lost the pool")
			}
		} else if out["tag"] != plan.udp[via] || out["network"] != "udp" || out["detour"] != "nic_b" {
			t.Fatal("UDP association is not pinned")
		}
	}
	delete(eps, "nic_b")
	if _, err := opts.upstreamOutbounds(p.rules, eps, nil); err == nil {
		t.Fatal("pinned channel is missing")
	}
}
