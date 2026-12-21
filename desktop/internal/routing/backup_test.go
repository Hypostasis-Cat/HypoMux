package routing

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBackupRoundTripPreservesOrderAndExplicitEmptyList(t *testing.T) {
	order := []string{MatchIP, MatchDomain, MatchProcess}
	stamp := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	for _, input := range [][]Rule{
		nil, {{MatchType: "process", Value: "app.exe", Outbound: "nic_wifi", Disabled: true, Priority: 90},
			{MatchType: "ip", Value: "2001:db8::7/64", Outbound: "reject"}},
	} {
		encoded, err := EncodeBackup(input, order, stamp)
		if err != nil {
			t.Fatal(err)
		}
		var hdr struct {
			Format     string
			Version    int
			ExportedAt time.Time `json:"exported_at"`
		}
		if err = json.Unmarshal([]byte(encoded), &hdr); err != nil || hdr.Format != RoutingBackupFormat || hdr.Version != RoutingBackupVersion || !hdr.ExportedAt.Equal(stamp) {
			t.Fatal(hdr, err)
		}
		b, err := ParseBackup([]byte(" \xef\xbb\xbf \n" + encoded))
		if err != nil || b.Rules == nil || len(b.Rules) != len(input) || !slices.Equal(b.MatchOrder, order) {
			t.Fatal(b, err)
		}
		if len(input) > 0 && (b.Rules[0].Value != "2001:db8::/64" || b.Rules[0].Priority != 2 || !b.Rules[1].Disabled || input[0].Priority != 90) {
			t.Fatal(b, input)
		}
		again, err := EncodeBackup(b.Rules, b.MatchOrder, stamp)
		if err != nil || again != encoded {
			t.Fatal("backup changed after a round trip", err)
		}
	}
}

func TestBackupRejectsCompetingMatchExpressions(t *testing.T) {
	for _, row := range []string{
		`{"match_type":"domain","value":"a.test","domain":["b.test"],"outbound":"direct"}`,
		`{"match_type":"ip","ip_cidr":["2001:db8::/32"],"process_name":"app.exe","outbound":"direct"}`,
		`{"domain":"a.test","ip":"192.0.2.1","outbound":"direct"}`,
		`{"match_type":"ip","domain":"a.test","outbound":"direct"}`,
	} {
		if _, err := ParseBackup([]byte("[" + row + "]")); err == nil {
			t.Fatal("discarded a match expression", row)
		}
	}
	old, err := ParseBackup([]byte(`[{"MATCH_TYPE":"domain","DOMAIN":["a.test","b.test"],"Disabled":true,"outbound":"direct"}]`))
	if err != nil || len(old.Rules) != 2 || !old.Rules[0].Disabled || !old.Rules[1].Disabled {
		t.Fatal(old, err)
	}
}

func TestBackupAcceptsLegacyListsAndRejectsAmbiguousDrafts(t *testing.T) {
	for _, data := range []string{" \n[] ", `{"routing_rules":[]}`, `{"RulES":[],"Version":2}`, `{"format":"hypomux-routing-rules","version":"2","rules":[]}`} {
		b, err := ParseBackup([]byte(data))
		if err != nil || b.Rules == nil || !ValidMatchOrder(b.MatchOrder) {
			t.Fatal(data, b, err)
		}
	}
	for _, data := range []string{"", "null", "{}", " [\xff] ", `{"rules":null}`, `{"rules":[],"rules":[]}`, `{"format":null,"rules":[]}`, `{"rules":[{"domain":"site.test","disabled":null,"outbound":"direct"}]}`, `{"rules":[{"domain":"site.test","outbound":"direct","outbound":"reject"}]}`, `{"rules":[],"routing_rules":[]}`,
		`{"format":"other","rules":[]}`, `{"FORMAT":"foreign","rules":[]}`, `{"VERSION":999,"rules":[]}`, `{"RULES":[],"routing_rules":[]}`, `{"version":4,"rules":[]}`, `{"format":"hypomux-routing-rules","rules":[]}`,
		`{"version":"1.2","rules":[]}`, `{"rules":[],"match_order":"ip"}`, `{"rules":[],"match_order":["ip","ip","domain"]}`,
		`{"rules":[],"match_order":null}`, `{"rules":[{"process_name":"one.exe","outbound":"direct"},{}]}`} {
		if _, err := ParseBackup([]byte(data)); err == nil {
			t.Errorf("accepted %q", data)
		}
	}
	if _, err := EncodeBackup(nil, nil, time.Time{}); err == nil {
		t.Error("encoded invalid order")
	}
}

func TestNormalizedConflictsCannotSilentlyDropRules(t *testing.T) {
	first := Rule{MatchType: MatchIP, Value: "192.0.2.4/24", Outbound: "direct"}
	alias := Rule{MatchType: MatchIP, Value: "192.0.2.0/24", Outbound: "direct"}
	dedup, err := NormalizeStrict([]Rule{first, alias})
	if err != nil || len(dedup) != 1 {
		t.Fatal(dedup, err)
	}
	for _, mutate := range []func(*Rule){
		func(rule *Rule) { rule.Outbound = "reject" },
		func(rule *Rule) { rule.Disabled = true },
		func(rule *Rule) { rule.Priority = 10 },
	} {
		conflict := alias
		mutate(&conflict)
		result, err := NormalizeStrict([]Rule{first, conflict})
		if result != nil || err == nil || !strings.Contains(err.Error(), "冲突") {
			t.Fatalf("conflict lost: %v, %v", result, err)
		}
	}
}
