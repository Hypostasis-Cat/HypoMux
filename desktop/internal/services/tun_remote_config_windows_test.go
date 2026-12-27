//go:build windows

package services

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/mpcatalog"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
)

func TestTUNRemoteIPv6Staging(t *testing.T) {
	const fixed = "1.1.1.1:443"
	for _, tc := range []struct {
		name, kind, value, grant string
		selected6, other6        bool
		want6, fallback          bool
	}{
		{"dual-default-all-uplinks-ipv4", "default", "", "dual", false, false, true, false},
		{"dual-default-dual", "default", "", "dual", true, false, true, false},
		{"dual-ipv6-range-all-uplinks-ipv4", "ip", "2400:3200::/48", "dual", false, false, true, false},
		{"dual-process-all-uplinks-ipv4", "process", "example.exe", "dual", false, false, true, false},
		{"dual-domain-unselected-ipv6", "domain", "example.org", "dual", false, true, true, false},
		{"dual-domain-dual", "domain", "example.org", "dual", true, true, true, false},
		{"public-process-unselected-ipv6", "process", "example.exe", "public", false, true, true, false},
		{"public-domain-dual", "domain", "example.org", "public", true, false, true, false},
		{"public-domain-ipv4-only", "domain", "example.org", "public", false, false, false, false},
		{"public-ipv4-range", "ip", "1.1.1.0/24", "public", true, false, true, true},
		{"fixed-domain-unselected-ipv6", "domain", "example.org", fixed, false, true, true, false},
		{"fixed-process-dual", "process", "example.exe", fixed, true, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HYPOMUX_DATA_DIR", dir)
			st := config.Open(dir, config.Autostart{})
			cfg, links := testLinkPlan()
			cfg.DefaultOutbound = "aggregation"
			cfg.RoutingRules = []routing.Rule{{MatchType: tc.kind, Value: tc.value, Outbound: "remote_lab", RemoteTarget: tc.grant}}
			if tc.kind == "default" {
				cfg.DefaultOutbound = "remote_lab"
				cfg.RoutingRules = nil
			}
			if tc.selected6 {
				links[0].SourceIPv6 = "2001:db8::10"
			}
			p, err := compileWithTargets(cfg, links, true, "Pool", nil, map[string]string{"remote_lab": tc.grant})
			if err != nil {
				t.Fatal(err)
			}
			if p.remote["remote_lab"] != tc.grant || len(p.remote) != 1 {
				t.Fatal("wrong set of active listeners", p.remote)
			}
			launch := tunLaunch{
				startAttempt: &startAttempt{
					service:  &EngineService{settings: st, rules: rulepublish.New(dir, nil)},
					settings: cfg, base: st.Revisions(), mode: "tun", network: p, policy: "auto",
				},
				prepared: preparedTUNDNS{Result: dnsResolveResult{Transport: "udp", Server: "192.0.2.53:53"}},
				remote:   map[string]engineclient.MultipathProxy{"remote_lab": {Address: "127.0.0.1:42351", User: "fixture", Password: "fake-credential-fixture"}},
			}
			launch.started.Endpoints.Channels = map[string]string{"aggregation": "127.0.0.1:19513"}
			err = launch.writeConfigWithAddresses(t.Context(), func() ([]net.Addr, error) {
				addrs := []net.Addr{&net.IPNet{IP: net.ParseIP("192.0.2.10")}, &net.IPNet{IP: net.IPv6loopback}, &net.IPAddr{IP: net.ParseIP("fe80::1")}}
				if tc.other6 {
					addrs = append(addrs, &net.IPNet{IP: net.ParseIP("2001:db8::99")})
				}
				return addrs, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"ipv4_fallback_config_path", "ipv4_fallback_sha256"} {
				if (launch.params[field] != "") != tc.fallback {
					t.Fatalf("unexpected %s: %v", field, launch.params[field])
				}
			}
			path := launch.params["config_path"].(string)
			checkSingBoxConfig(t, launch.params["executable"].(string), path)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				Inbounds []struct {
					Address  []string
					Excluded []string `json:"route_exclude_address"`
				}
				DNS struct{ Servers []map[string]any }
			}
			if err = json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			in := doc.Inbounds[0]
			if (len(in.Address) == 2) != tc.want6 || slices.Contains(in.Excluded, "fe80::/10") != tc.want6 {
				t.Fatalf("wrong TUN address families: %+v", in)
			}
			dns := doc.DNS.Servers[0]
			if dns["inet4_bind_address"] != "192.0.2.10" || (dns["inet6_bind_address"] != nil) != tc.selected6 {
				t.Fatalf("DNS acquired an unselected uplink: %v", dns)
			}
		})
	}
}

func TestTUNRemoteIPv6InspectionFailure(t *testing.T) {
	p := networkPlan{rules: []routing.Rule{{MatchType: "process", Outbound: "remote_lab", RemoteTarget: routing.PublicTarget}}}
	failure := errors.New("cannot list addresses")
	inspect := func() ([]net.Addr, error) { return nil, failure }
	if _, err := p.remoteIPv6Guard(inspect); !errors.Is(err, failure) {
		t.Fatal("incomplete host inventory treated as IPv4-only")
	}
	p.rules[0].Disabled = true
	p.rules = append(p.rules, routing.Rule{MatchType: "domain", Outbound: "direct"})
	if guard, err := p.remoteIPv6Guard(inspect); err != nil || guard {
		t.Fatal("local or disabled rules required host inspection")
	}
}

func TestTUNRemotePinnedConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	pub := rulepublish.New(dir, nil)
	rules := []routing.Rule{{MatchType: "ip", Value: "192.0.2.1/32", Outbound: "remote_lab"}}
	opts := tunConfigOptions{
		Rules: &tunRulePlan{publisher: pub}, DNSPolicy: "system", IPv4Address: "172.23.101.1/30",
		Remote:        map[string]engineclient.MultipathProxy{"remote_lab": {Address: "127.0.0.1:42351", User: "fixture", Password: "fake-credential-fixture"}},
		RemoteTargets: map[string]string{"remote_lab": "192.0.2.1:7443"},
	}
	for _, bad := range []map[string]engineclient.MultipathProxy{nil, {"remote_lab": {Address: "0.0.0.0:42351", User: "test", Password: "fake-credential-fixture"}}, {"remote_lab": {Address: "127.0.0.1:42351"}}} {
		if _, err := remoteSOCKS(rules, opts.RemoteTargets, bad, ""); err == nil {
			t.Fatal("accepted untrusted endpoint")
		}
	}
	if _, err := remoteSOCKS(rules, map[string]string{"remote_lab": "192.0.2.2:7443"}, opts.Remote, ""); err == nil {
		t.Fatal("mismatched plan")
	}
	if checkRemoteExclusions(opts.RemoteTargets, []string{"192.0.2.0/24"}) == nil || checkRemoteExclusions(opts.RemoteTargets, dnsBootstrapRouteExclusions(dnsResolveResult{Server: "192.0.2.1"})) == nil {
		t.Fatal("accepted an IP excluded by the OS")
	}
	if err := os.Mkdir(filepath.Join(dir, "multipath"), 0700); err != nil {
		t.Fatal(err)
	}
	pathPlan := filepath.Join(dir, "multipath", "plan.json")
	const emptyPlan = `{"version":1,"nodes":[],"adapters":[],"remote_exits":[]}`
	if err := os.WriteFile(pathPlan, []byte(emptyPlan), 0600); err != nil {
		t.Fatal(err)
	}
	_, opts.Rules.digest = mpcatalog.Snapshot(dir, nil)
	if len(opts.Rules.digest) != 64 {
		t.Fatal("test catalog digest")
	}
	for _, fallback := range []bool{false, true} {
		opts.IPv6Available = !fallback
		opts.ConfigName = "sing-box.json"
		if fallback {
			opts.ConfigName = "sing-box-ipv4.json"
		}
		exe, path, _, err := writeSingBoxConfigWithOptions(map[string]string{"aggregation": "127.0.0.1:19103"}, AdapterView{}, dnsResolveResult{}, rules, compatibilityPlan{}, false, opts)
		if err != nil {
			t.Fatal(err)
		}
		checkSingBoxConfig(t, exe, path)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var conf struct {
			Out   []map[string]any `json:"outbounds"`
			Route struct {
				Rules []map[string]any `json:"rules"`
			} `json:"route"`
		}
		if err := json.Unmarshal(data, &conf); err != nil {
			t.Fatal(err)
		}
		n, m := 0, 0
		for _, v := range conf.Out {
			if v["tag"] == "remote_lab" {
				n++
				if v["network"] != "tcp" || v["server"] != "127.0.0.1" || v["username"] != "fixture" || v["password"] != "fake-credential-fixture" {
					t.Fatal("missing auth")
				}
			}
		}
		for i, r := range conf.Route.Rules {
			if r["outbound"] == "remote_lab" {
				m++
				if r["mode"] != "and" || r["override_address"] != "192.0.2.1" || conf.Route.Rules[i+1]["action"] != "reject" {
					t.Fatal("unprotected remote rule")
				}
			}
		}
		if n != 1 || m != 1 {
			t.Fatal(n, m)
		}
		// Export a non-runnable fixture for isolated acceptance. Keep the real
		// compiler's watched rule content inline rather than copying temp paths.
		if fallback && os.Getenv("HYPOMUX_EXPORT_MP_FIXTURE") != "" {
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			delete(doc, "experimental")
			route := doc["route"].(map[string]any)
			for _, raw := range route["rule_set"].([]any) {
				set := raw.(map[string]any)
				b, err := os.ReadFile(set["path"].(string))
				if err != nil {
					t.Fatal(err)
				}
				var v map[string]any
				if err := json.Unmarshal(b, &v); err != nil {
					t.Fatal(err)
				}
				delete(set, "path")
				delete(set, "format")
				set["type"], set["rules"] = "inline", v["rules"]
			}
			delete(doc, "inbounds")
			data, err = json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(os.Getenv("HYPOMUX_EXPORT_MP_FIXTURE"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write(data); err != nil {
				t.Fatal(err)
			}
			if err = f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	b, err := os.ReadFile(pub.ManifestPath())
	if err != nil || strings.Contains(string(b), "fake-credential-fixture") {
		t.Fatal("manifest leaked a credential")
	}
	if needs, _ := pub.RestartRequirement(rules, nil); needs {
		t.Fatal("fresh manifest")
	}
	if err := os.WriteFile(pathPlan, []byte(emptyPlan+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if needs, reason := pub.RestartRequirement(rules, nil); !needs || reason != "remote_exit" {
		t.Fatal("plan change did not require restart")
	}
	if _, err := pub.WritePinnedPlan(rules, nil, nil, "system", nil, opts.Rules.digest); err == nil {
		t.Fatal("plan changed during startup")
	}
	if err := os.WriteFile(pathPlan, []byte(emptyPlan), 0600); err != nil {
		t.Fatal(err)
	}
	if needs, reason := pub.RestartRequirement(nil, nil); !needs || reason != "remote_exit" {
		t.Fatal("removal not pinned")
	}
	before, err := filepath.Glob(filepath.Join(pub.Directory(), "ip-*.json"))
	if err != nil || len(before) == 0 {
		t.Fatal("missing watched files")
	}
	snapshot := map[string]string{}
	for _, f := range before {
		data, _ := os.ReadFile(f)
		snapshot[f] = string(data)
	}
	committed := false
	published, err := pub.Commit(nil, nil, nil, func() error { return nil }, func() error { committed = true; return nil })
	if err != nil || published || !committed {
		t.Fatal("partial hot reload", err)
	}
	for _, f := range before {
		data, _ := os.ReadFile(f)
		if snapshot[f] != string(data) {
			t.Fatal("removed a running guard")
		}
	}
}

func TestTUNRemoteNoImplicitMembership(t *testing.T) {
	cfg, inventory := testLinkPlan()
	cfg.RoutingRules = []routing.Rule{{MatchType: "ip", Value: "1.1.1.1", Outbound: "remote_x"}}
	if _, err := compileNetwork(cfg, inventory, true, "Office", nil); err == nil {
		t.Fatal("accepted unpaired exit")
	}
	p, err := compileWithTargets(cfg, inventory, true, "Office", nil, map[string]string{"remote_x": "1.1.1.1:443", "remote_y": "9.9.9.9:443"})
	if err != nil || len(p.remote) != 1 || p.remote["remote_x"] != "1.1.1.1:443" || len(p.Members) != 1 || p.Members[0] != "{A}" {
		t.Fatal("membership changed", err)
	}
	if p, err := compileNetwork(cfg, inventory, false, "", nil); err != nil || len(p.remote) != 0 {
		t.Fatal("proxy mode requested remote exit", err)
	}
	cfg.RoutingRules[0].Disabled = true
	if p, err := compileNetwork(cfg, inventory, true, "Office", nil); err != nil || len(p.remote) != 0 {
		t.Fatal("disabled exit activated", err)
	}
}

func TestTUNCloudDefaultAndPinnedOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	cfg, inventory := testLinkPlan()
	cfg.DefaultOutbound = "remote_cloud"
	cfg.RoutingRules = []routing.Rule{{MatchType: routing.MatchIP, Value: "1.1.1.1/32", Outbound: "remote_pinned", RemoteTarget: "1.1.1.1:443"}}
	grants := map[string]string{"remote_cloud": "dual", "remote_pinned": "1.1.1.1:443", "remote_unused": "dual"}
	if p, err := compileWithTargets(cfg, inventory, false, "Pool", nil, grants); err != nil || len(p.remote) != 0 || p.cloudDefault {
		t.Fatal("proxy mode inherited TUN exits", err)
	}
	p, err := compileWithTargets(cfg, inventory, true, "Pool", nil, grants)
	if err != nil || !p.cloudDefault || len(p.remote) != 2 || p.remote[cfg.DefaultOutbound] != "dual" || p.remote["remote_pinned"] != "1.1.1.1:443" {
		t.Fatal("unexpected cloud listeners", p.remote, err)
	}
	proxies := map[string]engineclient.MultipathProxy{
		"remote_cloud":  {Address: "127.0.0.1:42351", User: "fixture", Password: "fake-credential-cloud"},
		"remote_pinned": {Address: "127.0.0.1:42352", User: "fixture", Password: "fake-credential-pinned"},
	}
	opts := tunConfigOptions{DefaultOutbound: cfg.DefaultOutbound, DNSPolicy: "system",
		GuardRemoteIPv6: true, Remote: proxies, RemoteTargets: p.remote, IPv4Address: "172.23.101.1/30"}
	write := func(o tunConfigOptions) (string, string, error) {
		exe, path, _, err := writeSingBoxConfigWithOptions(map[string]string{"aggregation": "127.0.0.1:19103"},
			AdapterView{}, dnsResolveResult{}, p.rules, compatibilityPlan{}, false, o)
		return exe, path, err
	}
	for _, mutate := range []func(*tunConfigOptions){
		func(o *tunConfigOptions) { o.GuardRemoteIPv6 = false },
		func(o *tunConfigOptions) {
			o.Remote = map[string]engineclient.MultipathProxy{"remote_pinned": proxies["remote_pinned"]}
		},
		func(o *tunConfigOptions) {
			o.RemoteTargets = map[string]string{"remote_cloud": "public", "remote_pinned": "1.1.1.1:443"}
		},
		func(o *tunConfigOptions) { o.Local.OnlyApps = true },
	} {
		bad := opts
		mutate(&bad)
		if _, _, err := write(bad); err == nil {
			t.Fatal("unsafe default accepted")
		}
	}
	exe, path, err := write(opts)
	if err != nil {
		t.Fatal(err)
	}
	checkSingBoxConfig(t, exe, path)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Route struct {
			Final string
			Rules []map[string]any
		}
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	rules := doc.Route.Rules
	end := len(rules)
	if end < 5 || doc.Route.Final != cfg.DefaultOutbound || rules[end-1]["action"] != "reject" ||
		rules[end-2]["outbound"] != cfg.DefaultOutbound || rules[end-2]["udp_connect"] != true ||
		rules[end-3]["outbound"] != "system-direct" || rules[end-3]["protocol"] != "dns" || rules[end-3]["port"] != float64(53) {
		t.Fatal("missing terminal cloud route, DNS handling or rejection guard")
	}
	if !slices.ContainsFunc(rules[:end-3], func(r map[string]any) bool {
		return r["outbound"] == "remote_pinned" && r["override_address"] == "1.1.1.1"
	}) {
		t.Fatal("cloud default swallowed a restricted exit")
	}
}
