package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func testRuleDNSSingBox(t *testing.T) string {
	t.Helper()
	if executable := strings.TrimSpace(os.Getenv("HYPOMUX_TEST_SING_BOX")); executable != "" {
		return executable
	}
	if runtime.GOOS == "windows" {
		executable, err := resolveRuntimeAsset("sing-box.exe")
		if err != nil {
			t.Fatal(err)
		}
		return executable
	}
	script := filepath.Join(t.TempDir(), "sing-box")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho 'sing-box version 1.14.0'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func TestGeneratedTunConfigIncludesRuleDNSServer(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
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
		tunConfigOptions{DNSPolicy: "auto", IPv6Available: true, Executable: testRuleDNSSingBox(t)},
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
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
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
		tunConfigOptions{DNSPolicy: "auto", IPv6Available: true, Executable: testRuleDNSSingBox(t)},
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

func routeRuleMatches(rule map[string]any, domain, process string) bool {
	if rule["type"] == "logical" {
		mode, _ := rule["mode"].(string)
		matched := mode == "and"
		for _, raw := range rule["rules"].([]any) {
			child := routeRuleMatches(raw.(map[string]any), domain, process)
			if mode == "and" {
				matched = matched && child
			} else {
				matched = matched || child
			}
		}
		if invert, _ := rule["invert"].(bool); invert {
			return !matched
		}
		return matched
	}
	hasDomain, domainMatched := false, false
	if domains, ok := rule["domain"].([]string); ok {
		hasDomain = true
		for _, value := range domains {
			if strings.EqualFold(domain, value) {
				domainMatched = true
			}
		}
	}
	if suffixes, ok := rule["domain_suffix"].([]string); ok {
		hasDomain = true
		for _, suffix := range suffixes {
			if strings.HasSuffix(strings.ToLower(domain), strings.ToLower(suffix)) {
				domainMatched = true
			}
		}
	}
	if regexes, ok := rule["domain_regex"].([]string); ok {
		hasDomain = true
		for _, expression := range regexes {
			if matched, err := regexp.MatchString(expression, domain); err == nil && matched {
				domainMatched = true
			}
		}
	}
	if hasDomain && !domainMatched {
		return false
	}
	if processes, ok := rule["process_name"].([]string); ok {
		found := false
		for _, value := range processes {
			if strings.EqualFold(process, value) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func ruleDNSServerTags(t *testing.T, plan ruleDNSPlan) map[string]string {
	t.Helper()
	tags := map[string]string{}
	for _, raw := range plan.servers {
		server := raw.(map[string]any)
		tags[server["server"].(string)] = server["tag"].(string)
	}
	return tags
}

func matchingRuleDNSServers(plan ruleDNSPlan, domain, process string) []string {
	var servers []string
	for _, raw := range plan.resolveRules {
		rule := raw.(map[string]any)
		if routeRuleMatches(rule, domain, process) {
			servers = append(servers, rule["server"].(string))
		}
	}
	return servers
}

func TestRuleDNSResolveConditionsAreMutuallyExclusive(t *testing.T) {
	adapter := AdapterView{Name: "Ethernet", Address: "192.0.2.10"}
	options := tunConfigOptions{DNSPolicy: "auto", IPv6Available: true}

	t.Run("parent-child domains", func(t *testing.T) {
		rules, err := routing.NormalizeStrict([]routing.Rule{
			{MatchType: routing.MatchDomain, Value: "review.test", Outbound: "direct", DNSServer: "192.0.2.53:5353", DNSQueryType: "A"},
			{MatchType: routing.MatchDomain, Value: "dev.review.test", Outbound: "direct", DNSServer: "192.0.2.54:5353", DNSQueryType: "A"},
		})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := buildRuleDNS(rules, adapter, options)
		if err != nil {
			t.Fatal(err)
		}
		tags := ruleDNSServerTags(t, plan)
		if got := matchingRuleDNSServers(plan, "dev.review.test", "other.exe"); len(got) != 1 || got[0] != tags["192.0.2.54"] {
			t.Fatalf("child domain matched %v, want only child DNS", got)
		}
		if got := matchingRuleDNSServers(plan, "review.test", "other.exe"); len(got) != 1 || got[0] != tags["192.0.2.53"] {
			t.Fatalf("parent domain matched %v, want only parent DNS", got)
		}
		if got := matchingRuleDNSServers(plan, "other.review.test", "other.exe"); len(got) != 1 || got[0] != tags["192.0.2.53"] {
			t.Fatalf("other subdomain matched %v, want only parent DNS", got)
		}

		// An explicit higher priority on the parent must exclude the child rule.
		rules, err = routing.NormalizeStrict([]routing.Rule{
			{MatchType: routing.MatchDomain, Value: "review.test", Outbound: "direct", DNSServer: "192.0.2.53:5353", DNSQueryType: "A", Priority: 10},
			{MatchType: routing.MatchDomain, Value: "dev.review.test", Outbound: "direct", DNSServer: "192.0.2.54:5353", DNSQueryType: "A"},
		})
		if err != nil {
			t.Fatal(err)
		}
		plan, err = buildRuleDNS(rules, adapter, options)
		if err != nil {
			t.Fatal(err)
		}
		tags = ruleDNSServerTags(t, plan)
		if got := matchingRuleDNSServers(plan, "dev.review.test", "other.exe"); len(got) != 1 || got[0] != tags["192.0.2.53"] {
			t.Fatalf("priority parent matched %v, want only parent DNS", got)
		}
	})

	t.Run("process and domain overlap", func(t *testing.T) {
		rules, err := routing.NormalizeStrict([]routing.Rule{
			{MatchType: routing.MatchProcess, Value: "app.exe", Outbound: "direct", DNSServer: "192.0.2.53:5353", DNSQueryType: "A"},
			{MatchType: routing.MatchDomain, Value: "overlap.test", Outbound: "direct", DNSServer: "192.0.2.54:5353", DNSQueryType: "A"},
		})
		if err != nil {
			t.Fatal(err)
		}
		plan, err := buildRuleDNS(rules, adapter, options)
		if err != nil {
			t.Fatal(err)
		}
		tags := ruleDNSServerTags(t, plan)
		if got := matchingRuleDNSServers(plan, "overlap.test", "app.exe"); len(got) != 1 || got[0] != tags["192.0.2.53"] {
			t.Fatalf("overlapping process matched %v, want only process DNS", got)
		}
		if got := matchingRuleDNSServers(plan, "overlap.test", "other.exe"); len(got) != 1 || got[0] != tags["192.0.2.54"] {
			t.Fatalf("other process matched %v, want only domain DNS", got)
		}
		if got := matchingRuleDNSServers(plan, "unrelated.test", "app.exe"); len(got) != 1 || got[0] != tags["192.0.2.53"] {
			t.Fatalf("process only matched %v, want process DNS", got)
		}

		rules, err = routing.NormalizeStrict([]routing.Rule{
			{MatchType: routing.MatchProcess, Value: "app.exe", Outbound: "direct", DNSServer: "192.0.2.53:5353", DNSQueryType: "A"},
			{MatchType: routing.MatchDomain, Value: "overlap.test", Outbound: "direct", DNSServer: "192.0.2.54:5353", DNSQueryType: "A", Priority: 10},
		})
		if err != nil {
			t.Fatal(err)
		}
		plan, err = buildRuleDNS(rules, adapter, options)
		if err != nil {
			t.Fatal(err)
		}
		tags = ruleDNSServerTags(t, plan)
		if got := matchingRuleDNSServers(plan, "overlap.test", "app.exe"); len(got) != 1 || got[0] != tags["192.0.2.54"] {
			t.Fatalf("priority domain matched %v, want only domain DNS", got)
		}
	})
}

func TestRuleDNSRejectsUnavailableServer(t *testing.T) {
	rules, err := routing.NormalizeStrict([]routing.Rule{{
		MatchType: routing.MatchProcess, Value: "app.exe", Outbound: "direct",
		DNSServer: "2001:db8::53", DNSQueryType: "AAAA",
	}})
	if err != nil {
		t.Fatal(err)
	}
	ipv4Only := AdapterView{Name: "Ethernet", Address: "192.0.2.10"}
	if plan, err := buildRuleDNS(rules, ipv4Only, tunConfigOptions{DNSPolicy: "auto", IPv6Available: true}); err == nil || !strings.Contains(err.Error(), "2001:db8::53") || !errors.Is(err, errRuleDNSUnavailable) {
		t.Fatalf("IPv6 DNS on IPv4-only egress: plan=%#v err=%v", plan, err)
	}
	dual := AdapterView{Name: "Ethernet", Address: "192.0.2.10", SourceIPv6: "2001:db8::10"}
	if plan, err := buildRuleDNS(rules, dual, tunConfigOptions{DNSPolicy: "auto", IPv6Available: false}); err == nil || !strings.Contains(err.Error(), "2001:db8::53") || !errors.Is(err, errRuleDNSUnavailable) {
		t.Fatalf("IPv6 DNS in IPv4 fallback: plan=%#v err=%v", plan, err)
	}

	ipv4Rules, err := routing.NormalizeStrict([]routing.Rule{{
		MatchType: routing.MatchProcess, Value: "app.exe", Outbound: "direct",
		DNSServer: "192.0.2.53", DNSQueryType: "A",
	}})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildRuleDNS(ipv4Rules, dual, tunConfigOptions{DNSPolicy: "auto", IPv6Available: false})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.servers) != 1 || len(plan.resolveRules) != 1 {
		t.Fatalf("IPv4 fallback plan = %#v", plan)
	}
	server := plan.servers[0].(map[string]any)
	if server["inet4_bind_address"] != "192.0.2.10" || server["inet6_bind_address"] != nil {
		t.Fatalf("IPv4 fallback server = %#v", server)
	}
	resolve := plan.resolveRules[0].(map[string]any)
	if resolve["strategy"] != "ipv4_only" {
		t.Fatalf("IPv4 fallback resolve = %#v", resolve)
	}
}

func TestRuleDNSWildcardMatchesAndPriority(t *testing.T) {
	adapter := AdapterView{Name: "Ethernet", Address: "192.0.2.10"}
	options := tunConfigOptions{DNSPolicy: "auto", IPv6Available: true}
	rules, err := routing.NormalizeStrict([]routing.Rule{
		{MatchType: routing.MatchDomain, Value: "*.review.test", Outbound: "direct", DNSServer: "192.0.2.53:5353", DNSQueryType: "A"},
		{MatchType: routing.MatchDomain, Value: "dev.review.test", Outbound: "direct", DNSServer: "192.0.2.54:5353", DNSQueryType: "A"},
		{MatchType: routing.MatchDomain, Value: "site*.example.test", Outbound: "direct", DNSServer: "192.0.2.55:5353", DNSQueryType: "A"},
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := buildRuleDNS(rules, adapter, options)
	if err != nil {
		t.Fatal(err)
	}
	tags := ruleDNSServerTags(t, plan)
	if got := matchingRuleDNSServers(plan, "dev.review.test", "other.exe"); len(got) != 1 || got[0] != tags["192.0.2.54"] {
		t.Fatalf("specific child matched %v, want only child DNS", got)
	}
	if got := matchingRuleDNSServers(plan, "other.review.test", "other.exe"); len(got) != 1 || got[0] != tags["192.0.2.53"] {
		t.Fatalf("wildcard child matched %v, want wildcard DNS", got)
	}
	if got := matchingRuleDNSServers(plan, "review.test", "other.exe"); len(got) != 0 {
		t.Fatalf("wildcard matched its root domain: %v", got)
	}
	if got := matchingRuleDNSServers(plan, "site001.example.test", "other.exe"); len(got) != 1 || got[0] != tags["192.0.2.55"] {
		t.Fatalf("glob wildcard matched %v, want glob DNS", got)
	}
}

func TestRuleDNSLargeNonOverlappingDomainsStayWithinCoreLimit(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	rules := make([]routing.Rule, 0, 300)
	for index := 0; index < 300; index++ {
		rules = append(rules, routing.Rule{
			MatchType: routing.MatchDomain, Value: fmt.Sprintf("site%03d.review.test", index),
			Outbound: "direct", DNSServer: "192.0.2.53:5353", DNSQueryType: "A",
		})
	}
	normalized, err := routing.NormalizeStrict(rules)
	if err != nil {
		t.Fatal(err)
	}
	_, configPath, _, err := writeSingBoxConfigWithOptions(
		map[string]string{"aggregation": "127.0.0.1:19103", "direct": "127.0.0.1:19104"},
		AdapterView{Name: "Ethernet", Address: "192.0.2.10"},
		dnsResolveResult{Transport: "udp", Server: "192.0.2.53"},
		normalized,
		normalizedCompatibilityPlan(nil, nil),
		true,
		tunConfigOptions{DNSPolicy: "auto", IPv6Available: true, Executable: testRuleDNSSingBox(t)},
	)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) >= 8<<20 {
		t.Fatalf("generated TUN config is %d bytes, exceeds Core 8 MiB limit", len(data))
	}
	var document struct {
		Route struct {
			Rules []map[string]any `json:"rules"`
		} `json:"route"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	ruleResolves := 0
	for _, rule := range document.Route.Rules {
		if rule["action"] != "resolve" {
			continue
		}
		if domains, ok := rule["domain"].([]any); ok && len(domains) == 300 {
			ruleResolves++
			if suffixes, ok := rule["domain_suffix"].([]any); !ok || len(suffixes) != 300 {
				t.Fatalf("merged resolve rule has %d suffixes, want 300", len(suffixes))
			}
			if _, nested := rule["rules"]; nested {
				t.Fatalf("non-overlapping rules generated exclusion conditions: %#v", rule)
			}
		}
	}
	if ruleResolves != 1 {
		t.Fatalf("generated %d merged resolve rules for 300 non-overlapping domains", ruleResolves)
	}
}

func TestGeneratedTunConfigRejectsUnusableRuleDNSInIPv4Fallback(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	rules, err := routing.NormalizeStrict([]routing.Rule{{
		MatchType: routing.MatchProcess, Value: "app.exe", Outbound: "direct",
		DNSServer: "2001:db8::53", DNSQueryType: "AAAA",
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = writeSingBoxConfigWithOptions(
		map[string]string{"aggregation": "127.0.0.1:19103", "direct": "127.0.0.1:19104"},
		AdapterView{Name: "Ethernet", Address: "192.0.2.10", SourceIPv6: "2001:db8::10"},
		dnsResolveResult{Transport: "udp", Server: "192.0.2.53"},
		rules,
		normalizedCompatibilityPlan(nil, nil),
		true,
		tunConfigOptions{DNSPolicy: "auto", IPv6Available: false, Executable: testRuleDNSSingBox(t)},
	)
	if err == nil || !strings.Contains(err.Error(), "2001:db8::53") {
		t.Fatalf("IPv4 fallback config accepted unusable IPv6 rule DNS: %v", err)
	}
}
