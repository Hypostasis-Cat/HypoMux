package routing

import (
	"encoding/json"
	"testing"
)

func TestRuleDNSQueryTypeParsingAndValidation(t *testing.T) {
	for input, want := range map[string]string{"a": "A", "AAAA": "AAAA", "both": "both", "any": "both", "": ""} {
		got, err := NormalizeDNSQueryType(input)
		if err != nil || got != want {
			t.Fatalf("NormalizeDNSQueryType(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	if _, err := NormalizeDNSQueryType("mx"); err == nil {
		t.Fatal("unsupported DNS query type accepted")
	}
	var rule Rule
	if err := json.Unmarshal([]byte(`{"match_type":"domain","value":"example.com","outbound":"direct","dns_query_type":"aaaa"}`), &rule); err != nil {
		t.Fatal(err)
	}
	rules, err := NormalizeStrict([]Rule{rule})
	if err != nil || rules[0].DNSQueryType != "AAAA" {
		t.Fatalf("NormalizeStrict = %#v, %v", rules, err)
	}
	if _, err := NormalizeStrict([]Rule{{MatchType: MatchIP, Value: "192.0.2.0/24", Outbound: "direct", DNSQueryType: "A"}}); err == nil {
		t.Fatal("IP rule accepted with DNS query type")
	}
}
