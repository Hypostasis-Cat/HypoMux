package routing

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func batchRules(scope string, count int, mixed bool) []Rule {
	rules := make([]Rule, count)
	for i := range rules {
		value := fmt.Sprintf("site-%d.example.org", i)
		if scope == MatchIP {
			value = fmt.Sprintf("2001:db8:%x::/48", i)
		}
		rules[i] = Rule{MatchType: scope, Value: value, Outbound: fmt.Sprintf("nic_%d", i%10)}
		if mixed && i%2 == 0 {
			rules[i] = Rule{MatchType: MatchProcess, Value: fmt.Sprintf("tool-%d.exe", i), Outbound: "direct", Priority: 2}
		}
	}
	return rules
}

func BenchmarkCompileRouting(b *testing.B) {
	for _, tc := range []struct {
		name, scope string
		count       int
		mixed       bool
	}{
		{"domains", MatchDomain, RoutingBatchMaxValues, false},
		{"ipv6", MatchIP, RoutingBatchMaxValues, false},
		{"mixed", MatchDomain, 400, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			rules := batchRules(tc.scope, tc.count, tc.mixed)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_, files, err := Compile("rules", rules, nil, nil, nil, true, nil)
				if err != nil {
					b.Fatal(err)
				}
				n := 0
				for _, file := range files {
					n += len(file.Data)
				}
				b.ReportMetric(float64(n), "bytes/plan")
			}
		})
	}
}

// Keep this independent of the batching code. Check the actual serialized files
// against the first matching manual rule, including cross-scope precedence.
type testFlow struct {
	process, domain string
	ip              netip.Addr
}

func (f testFlow) matches(field, value string) bool {
	switch field {
	case "process_name":
		return f.process == value
	case "domain":
		return f.domain == value
	case "domain_suffix":
		return strings.HasSuffix(f.domain, value)
	case "domain_regex":
		matched, err := regexp.MatchString(value, f.domain)
		return err == nil && matched
	case "ip_cidr":
		return netip.MustParsePrefix(value).Contains(f.ip)
	}
	return false
}

func (f testFlow) matchesRule(t *testing.T, rule map[string]any) bool {
	t.Helper()
	if rule["type"] == "logical" {
		and := rule["mode"] == "and"
		hit := and
		for _, child := range rule["rules"].([]any) {
			if f.matchesRule(t, child.(map[string]any)) != and {
				hit = !and
				break
			}
		}
		return hit != (rule["invert"] == true)
	}
	for field, raw := range rule {
		if !slices.Contains([]string{"domain", "domain_suffix", "domain_regex", "ip_cidr", "process_name"}, field) {
			t.Fatal("unexpected field", field)
		}
		for _, value := range raw.([]any) {
			if f.matches(field, value.(string)) {
				return true
			}
		}
	}
	return false
}

func TestCompileSessionWritesDefaultProxyAndRuleDNSManifest(t *testing.T) {
	rules, err := NormalizeStrict([]Rule{{
		MatchType: MatchDomain, Value: "github.com", Outbound: "direct",
		DNSServer: "192.0.2.53:5353", DNSQueryType: "A",
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, files, err := CompileSession("dir", rules, nil, nil, []string{"direct"}, true, nil, "", nil, "", nil, "proxy_default")
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	found := false
	for _, file := range files {
		if filepath.Base(file.Path) != ManifestName {
			continue
		}
		found = true
		if err := json.Unmarshal(file.Data, &manifest); err != nil {
			t.Fatal(err)
		}
	}
	if !found || manifest.DefaultProxy != "proxy_default" {
		t.Fatalf("manifest default proxy = %q, found=%t", manifest.DefaultProxy, found)
	}
	if len(manifest.RuleDNS) != 1 || manifest.RuleDNS[0].Value != "github.com" ||
		manifest.RuleDNS[0].DNSServer != "192.0.2.53:5353" || manifest.RuleDNS[0].DNSQueryType != "A" {
		t.Fatalf("manifest rule DNS = %#v", manifest.RuleDNS)
	}
}

func TestCompiledRoutingPreservesFirstMatch(t *testing.T) {
	rules, err := NormalizeStrict([]Rule{
		{MatchType: MatchDomain, Value: "example.org", Outbound: "direct", Priority: 1},
		{MatchType: MatchDomain, Value: "a.example.org", Outbound: "nic_wifi", Priority: 1},
		{MatchType: MatchDomain, Value: "b.a.example.org", Outbound: "direct", Priority: 1},
		{MatchType: MatchDomain, Value: "c.b.a.example.org", Outbound: OutboundReject, Priority: 1},
		{MatchType: MatchDomain, Value: "d.example.org", Outbound: OutboundReject, Priority: 0},
		{MatchType: MatchDomain, Value: "other.org", Outbound: "direct", Priority: 1},
		{MatchType: MatchIP, Value: "::/0", Outbound: "nic_wifi"},
		{MatchType: MatchIP, Value: "2001:db8::/32", Outbound: "direct"},
		{MatchType: MatchIP, Value: "2001:db8:1::/48", Outbound: "nic_wifi"},
		{MatchType: MatchIP, Value: "2001:db8:1::1/128", Outbound: OutboundReject},
		{MatchType: MatchIP, Value: "192.0.2.0/24", Outbound: "direct", Priority: 3},
		{MatchType: MatchIP, Value: "192.0.2.24/32", Outbound: OutboundReject, Priority: 2},
		{MatchType: MatchIP, Value: "192.0.2.25/32", Outbound: OutboundReject, Priority: 9, Disabled: true},
		{MatchType: MatchIP, Value: "198.51.100.0/24", Outbound: OutboundReject, Priority: 3},
		{MatchType: MatchProcess, Value: "one.exe", Outbound: "direct", Priority: 2},
		{MatchType: MatchProcess, Value: "two.exe", Outbound: "nic_wifi", Priority: 2},
		{MatchType: MatchProcess, Value: "three.exe", Outbound: OutboundReject, Priority: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	outbounds := []string{OutboundReject, "nic_wifi", "direct"}
	_, files, err := Compile("dir", rules, nil, nil, outbounds, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	watched := map[string][]map[string]any{}
	for _, file := range files {
		if filepath.Base(file.Path) == ManifestName {
			continue
		}
		var source struct {
			Rules []map[string]any `json:"rules"`
		}
		if err := json.Unmarshal(file.Data, &source); err != nil {
			t.Fatal(err)
		}
		watched[file.Path] = source.Rules
	}
	bindings := buildSingBoxRuleSetBindings("dir", outbounds)
	count := 0
	for _, process := range []string{"", "one.exe", "two.exe", "three.exe"} {
		for _, domain := range []string{"", "example.org", "a.example.org", "b.a.example.org", "c.b.a.example.org", "deep.c.b.a.example.org", "badexample.org", "d.example.org", "other.org"} {
			for _, ip := range []string{"2001:db8::1", "2001:db8:1::1", "2001:db8:1::2", "2001:db9::1", "192.0.2.24", "192.0.2.25", "198.51.100.2", "203.0.113.1"} {
				f := testFlow{process, domain, netip.MustParseAddr(ip)}
				want := ""
				for _, r := range rules {
					if r.Disabled {
						continue
					}
					if r.MatchType == MatchDomain && (f.matches("domain", r.Value) || f.matches("domain_suffix", "."+r.Value)) ||
						r.MatchType == MatchIP && f.matches("ip_cidr", r.Value) ||
						r.MatchType == MatchProcess && f.matches("process_name", r.Value) {
						want = r.Outbound
						break
					}
				}
				got := ""
			outer:
				for _, b := range bindings {
					if b.Scope == ruleSetScopeEarlyIP || b.Scope == ruleSetScopeCustomIP {
						continue
					}
					for _, r := range watched[b.Path] {
						if f.matchesRule(t, r) {
							got = b.Outbound
							break outer
						}
					}
				}
				if got != want {
					t.Fatalf("flow %+v routed to %q, want %q", f, got, want)
				}
				count++
			}
		}
	}
	t.Logf("checked %d flows", count)
}
