//go:build windows

package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// Exercise staging itself. Starting a valid primary must not depend on
// whether the configured DNS servers can also support the optional retry.
func TestTUNStageDNSBindings(t *testing.T) {
	v6 := dnsResolveResult{Transport: "dot", Server: "dns.example@[2001:db8::53]:853"}
	v4 := dnsResolveResult{Transport: "dot", Server: "dns.example@192.0.2.53:853"}
	for _, tc := range []struct {
		name, policy string
		prepared     preparedTUNDNS
		fallback     bool
	}{
		{"v6-pool-only", "dot", preparedTUNDNS{Result: v6, Pool: []dnsResolveResult{v6}}, false},
		{"mixed-pool", "dot", preparedTUNDNS{Result: v6, Pool: []dnsResolveResult{v6, v4}}, true},
		{"v6-single", "off", preparedTUNDNS{Result: dnsResolveResult{Transport: "udp", Server: "[2001:db8::53]:53"}}, false},
		{"v4-single", "off", preparedTUNDNS{Result: dnsResolveResult{Transport: "udp", Server: "192.0.2.53:53"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HYPOMUX_DATA_DIR", dir)
			st := config.Open(dir, config.Autostart{})
			settings, links := testLinkPlan()
			links[1].Selected = true
			links[1].SourceIPv6 = "2001:db8::11"
			settings.DefaultOutbound = "nic_wifi"
			settings.DNSPolicy = tc.policy
			// Cover automatic group selection as well as a pinned DNS adapter.
			if tc.policy == "dot" {
				settings.DNSEgressMode = config.DNSEgressAdapter
				settings.DNSAdapterID = links[1].ID
			}
			p, err := compileNetwork(settings, links, true, "Pool", nil)
			if err != nil {
				t.Fatal(err)
			}
			launch := tunLaunch{startAttempt: &startAttempt{
				service:  &EngineService{settings: st, rules: rulepublish.New(dir, nil)},
				settings: settings, base: st.Revisions(), mode: "tun", network: p, policy: tc.policy,
			}, prepared: tc.prepared}
			launch.started.Endpoints.Channels = map[string]string{"nic_wifi": "127.0.0.1:19512", "aggregation": "127.0.0.1:19513", "nic_ethernet": "127.0.0.1:19511"}
			if err := launch.writeConfig(context.Background()); err != nil {
				t.Fatal(err)
			}
			for _, fallback := range []bool{false, true} {
				path, digest := launch.params["config_path"].(string), launch.params["config_sha256"].(string)
				if fallback {
					path = launch.params["ipv4_fallback_config_path"].(string)
					digest = launch.params["ipv4_fallback_sha256"].(string)
				}
				if fallback && !tc.fallback {
					if path != "" || digest != "" {
						t.Fatal("IPv4 retry staged with only IPv6 resolvers")
					}
					continue
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				hash := sha256.Sum256(data)
				if digest != hex.EncodeToString(hash[:]) {
					t.Fatal("wrong digest")
				}
				checkSingBoxConfig(t, launch.params["executable"].(string), path)
				var doc struct {
					DNS      struct{ Servers []map[string]any }
					Inbounds []struct {
						Excluded []string `json:"route_exclude_address"`
					}
				}
				if err := json.Unmarshal(data, &doc); err != nil {
					t.Fatal(err)
				}
				dns := doc.DNS.Servers[0]
				if dns["bind_interface"] != "Office" || (tc.policy == "dot" && dns["type"] != "tls") {
					t.Fatalf("wrong resolver: %+v", dns)
				}
				if fallback {
					if dns["inet6_bind_address"] != nil || dns["server"] != "192.0.2.53" || dns["inet4_bind_address"] != "192.0.2.11" {
						t.Errorf("bad IPv4 binding: %+v", dns)
					}
					if !slices.Contains(doc.Inbounds[0].Excluded, "192.0.2.53/32") || slices.Contains(doc.Inbounds[0].Excluded, "2001:db8::53/128") {
						t.Errorf("bad IPv4 exclusions: %v", doc.Inbounds[0].Excluded)
					}
				} else if dns["inet6_bind_address"] != "2001:db8::11" {
					t.Fatalf("dual-stack binding lost: %+v", dns)
				}
			}
		})
	}
}

func TestTUNStageDNSBindingsSkipsOptionalIPv4FallbackForIPv6RuleDNS(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	st := config.Open(dir, config.Autostart{})
	settings, links := testLinkPlan()
	links[1].Selected = true
	links[1].SourceIPv6 = "2001:db8::11"
	settings.DefaultOutbound = "nic_wifi"
	settings.DNSPolicy = "dot"
	settings.DNSEgressMode = config.DNSEgressAdapter
	settings.DNSAdapterID = links[1].ID
	settings.RoutingRules = []routing.Rule{{
		MatchType: routing.MatchDomain, Value: "github.com", Outbound: "direct",
		DNSServer: "2001:db8::53", DNSQueryType: "AAAA",
	}}
	p, err := compileNetwork(settings, links, true, "Pool", nil)
	if err != nil {
		t.Fatal(err)
	}
	v6 := dnsResolveResult{Transport: "dot", Server: "dns.example@[2001:db8::53]:853"}
	v4 := dnsResolveResult{Transport: "dot", Server: "dns.example@192.0.2.53:853"}
	launch := tunLaunch{startAttempt: &startAttempt{
		service:  &EngineService{settings: st, rules: rulepublish.New(dir, nil)},
		settings: settings, base: st.Revisions(), mode: "tun", network: p, policy: settings.DNSPolicy,
	}, prepared: preparedTUNDNS{Result: v6, Pool: []dnsResolveResult{v6, v4}}}
	launch.started.Endpoints.Channels = map[string]string{"nic_wifi": "127.0.0.1:19512", "aggregation": "127.0.0.1:19513", "nic_ethernet": "127.0.0.1:19511"}
	err = launch.writeConfigWithAddresses(context.Background(), func() ([]net.Addr, error) {
		return []net.Addr{&net.IPNet{IP: net.ParseIP("192.0.2.10")}, &net.IPNet{IP: net.IPv6loopback}}, nil
	})
	if err != nil {
		t.Fatalf("optional IPv4 fallback blocked startup: %v", err)
	}
	if path := launch.params["ipv4_fallback_config_path"]; path != "" {
		t.Fatalf("staged IPv4 fallback with IPv6 rule DNS: %v", path)
	}
	data, err := os.ReadFile(launch.params["config_path"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "2001:db8::53") {
		t.Fatal("primary config lost IPv6 rule DNS server")
	}
	checkSingBoxConfig(t, launch.params["executable"].(string), launch.params["config_path"].(string))
}
