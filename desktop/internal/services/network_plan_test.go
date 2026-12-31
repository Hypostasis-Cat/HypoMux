package services

import (
	"slices"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func testLinkPlan() (config.Profile, []AdapterView) {
	x := config.Defaults()
	x.DefaultOutbound = "nic_{B}"
	x.SelectedAdapterIDs = []string{"{A}"}
	x.AllowedAdapterIDs = []string{"{A}", "{B}", "{C}"}
	return x, []AdapterView{
		{ID: "{A}", Name: "Pool", Address: "192.0.2.10", Kind: "ethernet", Operational: true, Selected: true, Allowed: true, Metric: 3},
		{ID: "{B}", Name: "Office", Address: "192.0.2.11", Kind: "wifi", Operational: true, Allowed: true, Metric: 1},
		{ID: "{C}", Name: "Idle", Address: "192.0.2.12", Kind: "ethernet", Operational: true, Allowed: true, Metric: 2},
	}
}

func TestNetworkPlanBindsDedicatedWithoutPoolingIt(t *testing.T) {
	x, available := testLinkPlan()
	plan, err := compileNetwork(x, available, true, "Office", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Bindings, []string{"{A}", "{B}"}) || !slices.Equal(plan.Members, []string{"{A}"}) || plan.dns.Adapter.ID != "{A}" || plan.bypass.Adapter.ID != "{A}" {
		t.Fatalf("invalid plan %+v", plan)
	}
	for _, c := range plan.Channels {
		if c.Name == "aggregation" && !slices.Equal(c.Adapters, []string{"Pool"}) {
			t.Fatal(c)
		}
	}
	x.DefaultOutbound = "aggregation"
	x.DNSEgressMode = config.DNSEgressSystem
	plan, err = compileNetwork(x, available, true, "Office", nil)
	if err != nil || plan.dns.Adapter.ID != "{B}" || plan.bypass.Adapter.ID != "{A}" {
		t.Fatalf("system egress: %+v %v", plan, err)
	}
	x.DNSEgressMode = config.DNSEgressAdapter
	x.DNSAdapterID = "{gone}"
	available[1].Name = "{gone}"
	if _, err = compileNetwork(x, available, true, "Pool", nil); err == nil {
		t.Fatal("reused alias stole DNS")
	}
	plan, err = compileNetwork(x, available, false, "", nil)
	if err != nil || !slices.Equal(plan.Bindings, []string{"{A}"}) || len(plan.Channels) > 0 {
		t.Fatalf("proxy mode inherited TUN: %+v %v", plan, err)
	}
}

func TestDefaultProxyNetworkPlan(t *testing.T) {
	x, available := testLinkPlan()
	server := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("a", 24), Name: "Office", Address: "192.168.0.1", Port: 1080, Protocol: "socks5"}}
	x.DefaultOutbound = "proxy_" + server.ID + "_nic_{B}"
	if _, err := compileNetwork(x, available, true, "Pool", nil); err == nil {
		t.Fatal("missing default proxy accepted")
	}
	x.ProxyServers = []routing.ProxyServer{server}
	p, err := compileNetwork(x, available, true, "Pool", nil)
	if err != nil || !slices.Equal(p.Bindings, []string{"{A}", "{B}"}) || len(p.rules) != 0 || p.defaultProxy != x.DefaultOutbound {
		t.Fatal("default must bind the dedicated NIC without adding manual rules", p, err)
	}
	if guard, err := p.remoteIPv6Guard(nil); err != nil || !guard {
		t.Fatal("default proxy did not guard IPv6", err)
	}
	available[1].Allowed = false
	if _, err := compileNetwork(x, available, true, "Pool", nil); err == nil {
		t.Fatal("unauthorized NIC accepted")
	}
}

func TestNetworkPlanAllowsOnlyRealGroups(t *testing.T) {
	x, available := testLinkPlan()
	x.DefaultOutbound = "aggregation"
	p, err := compileNetwork(x, available, true, "Pool", nil)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]any{}
	if p.setChannels(data, nil) == nil {
		t.Fatal("fabricated absent wireless group for old Core")
	}
	if err = p.setChannels(data, []string{"sparse_nic_channels"}); err != nil || data["sparse_nic_channels"] != true {
		t.Fatal(data, err)
	}
	for _, c := range p.Channels {
		if c.Name == "nic_wifi" {
			t.Fatal(c)
		}
	}
	x.DefaultOutbound = "nic_wifi"
	p, err = compileNetwork(x, available, true, "Pool", nil)
	if err != nil || p.setChannels(data, nil) != nil {
		t.Fatal(err)
	}
}

func TestRevocationChecksOnlyRelevantReferences(t *testing.T) {
	x, links := testLinkPlan()
	x.DNSEgressMode = config.DNSEgressAdapter
	x.DNSAdapterID = "{B}"
	x.RoutingRules = []routing.Rule{{Outbound: "nic_wifi"}, {Outbound: "nic_{C}", Disabled: true}}
	x.RuleSets = []routing.RuleSet{{Outbound: "nic_missing"}, {Outbound: "nic_{B}"}}
	err := config.CheckRevocation(x, "{B}", links)
	if err == nil {
		t.Fatal("accepted referenced device")
	}
	for _, name := range []string{"默认", "分流", "规则集", "DNS"} {
		if !strings.Contains(err.Error(), name) {
			t.Fatal(err)
		}
	}
	if err := config.CheckRevocation(x, "{C}", links); err != nil {
		t.Fatal(err)
	}
	x = config.Defaults()
	x.DefaultOutbound = "nic_wifi"
	links[2].Kind = "wifi"
	if err := config.CheckRevocation(x, "{B}", links); err != nil {
		t.Fatal(err)
	}
}

func TestChangingAllowedEgressIsExplicitAndDurable(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := config.New()
	x, links := testLinkPlan()
	x.DefaultOutbound = "aggregation"
	x.SelectedAdapterIDs = append(x.SelectedAdapterIDs, "absent")
	for _, id := range x.AllowedAdapterIDs {
		if err := cfg.SetEgressAllowed(id, true, links); err != nil {
			t.Fatal(err)
		}
	}
	if err := cfg.UpdateSelectedAdapters(x.SelectedAdapterIDs); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetEgressAllowed("{A}", false, links); err == nil {
		t.Fatal("revoked a current pool member")
	}
	if err := cfg.SetEgressAllowed("absent", false, links); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetEgressAllowed("{B}", false, links); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetEgressAllowed("unknown", true, links); err == nil {
		t.Fatal("invented link")
	}
	saved := config.New().Cached()
	if !slices.Equal(saved.AllowedAdapterIDs, []string{"{A}", "{C}"}) || !slices.Equal(saved.SelectedAdapterIDs, []string{"{A}"}) {
		t.Fatal(saved)
	}
}
