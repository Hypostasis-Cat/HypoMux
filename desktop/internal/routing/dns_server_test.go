package routing

import (
	"encoding/json"
	"testing"
	"time"
)

func TestRuleDNSServerNormalizationAndValidation(t *testing.T) {
	server, err := NormalizeDNSServer(" 2001:db8::1 ")
	if err != nil || server != "2001:db8::1" {
		t.Fatalf("NormalizeDNSServer(ipv6) = %q, %v", server, err)
	}
	server, err = NormalizeDNSServer("8.8.8.8:5353")
	if err != nil || server != "8.8.8.8:5353" {
		t.Fatalf("NormalizeDNSServer(port) = %q, %v", server, err)
	}
	for _, value := range []string{"dns.example.com", "https://dns.example/dns-query", "8.8.8.8:0", "224.0.0.1", "::", "fe80::1"} {
		if _, err := NormalizeDNSServer(value); err == nil {
			t.Fatalf("NormalizeDNSServer(%q) succeeded, want error", value)
		}
	}
	rules, err := NormalizeStrict([]Rule{
		{MatchType: MatchDomain, Value: "example.com", Outbound: "direct", DNSServer: " 8.8.8.8:5353 "},
		{MatchType: MatchProcess, Value: "game.exe", Outbound: "aggregation", DNSServer: "1.1.1.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		if rule.MatchType == MatchDomain && rule.DNSServer != "8.8.8.8:5353" {
			t.Fatalf("normalized DNS server = %q", rule.DNSServer)
		}
	}
	if _, err := NormalizeStrict([]Rule{{MatchType: MatchIP, Value: "1.2.3.4/32", Outbound: "direct", DNSServer: "8.8.8.8"}}); err == nil {
		t.Fatal("IP rule with DNS server was accepted")
	}
}

func TestRuleDNSServerBackupRoundTrip(t *testing.T) {
	rules := []Rule{{MatchType: MatchDomain, Value: "example.com", Outbound: "direct", DNSServer: "8.8.8.8"}}
	encoded, err := EncodeBackup(rules, []string{"process", "domain", "ip"}, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	backup, err := ParseBackup([]byte(encoded))
	if err != nil {
		t.Fatal(err)
	}
	if len(backup.Rules) != 1 || backup.Rules[0].DNSServer != "8.8.8.8" {
		t.Fatalf("backup rules = %#v", backup.Rules)
	}
	raw, err := json.Marshal(backup.Rules[0])
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["dns_server"] != "8.8.8.8" {
		t.Fatalf("marshaled rule = %s", raw)
	}
}

func TestRuleDNSServerRequiresRestart(t *testing.T) {
	base := Manifest{
		Outbounds:  []string{"direct"},
		UsesFakeIP: true,
		RuleDNS:    ruleDNSRules([]Rule{{MatchType: MatchDomain, Value: "example.com", Outbound: "direct"}}),
	}
	changed := []Rule{{MatchType: MatchDomain, Value: "example.com", Outbound: "direct", DNSServer: "8.8.8.8"}}
	if restart, reason := RestartRequirement(changed, nil, base); !restart || reason != "dns_server_changed" {
		t.Fatalf("RestartRequirement = %v, %q", restart, reason)
	}
	same := base
	same.RuleDNS = ruleDNSRules(changed)
	if restart, reason := RestartRequirement(changed, nil, same); restart {
		t.Fatalf("RestartRequirement = %v, %q", restart, reason)
	}
}
