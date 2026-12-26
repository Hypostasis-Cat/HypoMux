//go:build windows

package services

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/mpcatalog"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
)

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
		if _, err := remoteSOCKS(rules, opts.RemoteTargets, bad); err == nil {
			t.Fatal("accepted untrusted endpoint")
		}
	}
	if _, err := remoteSOCKS(rules, map[string]string{"remote_lab": "192.0.2.2:7443"}, opts.Remote); err == nil {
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
