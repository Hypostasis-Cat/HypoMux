package services

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestGeneratedTunConfigIncludesRuleDNSServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake sing-box probe script is POSIX-only")
	}
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	script := filepath.Join(t.TempDir(), "sing-box")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'sing-box version 1.14.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	endpoints := map[string]string{
		"aggregation": "127.0.0.1:19103",
		"direct":      "127.0.0.1:19104",
	}
	rules, err := routing.NormalizeStrict([]routing.Rule{{
		MatchType: routing.MatchDomain, Value: "example.com", Outbound: "direct", DNSServer: "8.8.8.8:5353",
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, configPath, _, err := writeSingBoxConfigWithOptions(
		endpoints,
		AdapterView{Name: "Ethernet", Address: "192.0.2.10"},
		dnsResolveResult{Transport: "udp", Server: "1.1.1.1"},
		rules,
		normalizedCompatibilityPlan(nil, nil),
		true,
		tunConfigOptions{DNSPolicy: "auto", IPv6Available: true, Executable: script},
	)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		DNS struct {
			Servers []map[string]any `json:"servers"`
		} `json:"dns"`
		Route struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	tag := ""
	for _, server := range document.DNS.Servers {
		if server["server"] == "8.8.8.8" && server["server_port"] == float64(5353) {
			tag, _ = server["tag"].(string)
		}
	}
	if tag == "" {
		t.Fatalf("rule DNS server missing from config: %s", data)
	}
	resolveAt, globalAt := -1, -1
	for index, rule := range document.Route.Rules {
		if rule["action"] != "resolve" {
			continue
		}
		if rule["server"] == tag {
			if domains, ok := rule["domain"].([]any); !ok || len(domains) != 1 || domains[0] != "example.com" {
				t.Fatalf("rule resolve rule = %#v", rule)
			}
			resolveAt = index
		} else if rule["type"] == "logical" {
			globalAt = index
		}
	}
	if resolveAt < 0 || globalAt < 0 || resolveAt >= globalAt {
		t.Fatalf("rule resolve=%d global resolve=%d rules=%#v", resolveAt, globalAt, document.Route.Rules)
	}
}

func TestGeneratedTunConfigIncludesRuleDNSQueryType(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake sing-box probe script is POSIX-only")
	}
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	script := filepath.Join(t.TempDir(), "sing-box")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'sing-box version 1.14.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	endpoints := map[string]string{
		"aggregation": "127.0.0.1:19103",
		"direct":      "127.0.0.1:19104",
	}
	rules, err := routing.NormalizeStrict([]routing.Rule{{
		MatchType: routing.MatchDomain, Value: "example.com", Outbound: "direct", DNSQueryType: "A",
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, configPath, _, err := writeSingBoxConfigWithOptions(
		endpoints,
		AdapterView{Name: "Ethernet", Address: "192.0.2.10"},
		dnsResolveResult{Transport: "udp", Server: "1.1.1.1"},
		rules,
		normalizedCompatibilityPlan(nil, nil),
		true,
		tunConfigOptions{DNSPolicy: "auto", IPv6Available: true, Executable: script},
	)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Route struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rule := range document.Route.Rules {
		if rule["action"] != "resolve" || rule["strategy"] != "ipv4_only" {
			continue
		}
		if domains, ok := rule["domain"].([]any); ok && len(domains) == 1 && domains[0] == "example.com" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing A-only resolve rule: %s", data)
	}
}
