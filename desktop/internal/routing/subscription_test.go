package routing

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestClashPayloadBoundariesAndNetworks(t *testing.T) {
	r, err := ParseSubscription([]byte("\ufeffpayload: # rules\n  - 'one.example' # note\n  - 203.0.113.7\n  - 2001:db8::/32\n  - '192.0.2.0/24'\n  - DOMAIN,extra.example,UNSUPPORTED\n  - IP-CIDR,192.0.2.1/32,other\nother:\n  - outside.example\n"))
	if err != nil || r.Ignored != 2 || r.Entries != 4 {
		t.Fatal(r, err)
	}
	body, _, err := EncodeSource(r.Rules)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeSource(body)
	want := []SourceRule{{"domain": {"one.example"}}, {"ip_cidr": {"192.0.2.0/24", "2001:db8::/32", "203.0.113.7/32"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	for _, bad := range []string{
		"payload: [one.example]\npayload: [two.example]",
		"payload: [one.example]\n---\npayload: [two.example]",
		"payload: [one.example, {bad: rule}]",
		"payload: [one.example, [two.example]]",
		"foo: &list [outside.example]\npayload: *list",
		"payload: [one.example]\nmalformed: [",
		"payload: [one.example, true]",
	} {
		if _, err := ParseSubscription([]byte(bad)); err == nil {
			t.Errorf("accepted malformed source %q", bad)
		}
	}
}

func TestParseSingBoxSourceSubscription(t *testing.T) {
	body := []byte(`{
		"version": 3,
		"rules": [
			{"domain_suffix": [".steampowered.com", ".steamcommunity.com"]},
			{"domain": ["example.com"]},
			{"domain_keyword": ["steam"]},
			{"ip_cidr": ["203.0.113.0/24"]},
			{"type": "logical", "mode": "and", "rules": []},
			{"port": [443]}
		]
	}`)
	result, err := ParseSubscription(body)
	if err != nil {
		t.Fatal(err)
	}
	if result.Format != RuleSetFormatSingBoxSource {
		t.Fatalf("format = %q", result.Format)
	}
	// The logical and port rules are not representable headless entries and must
	// be counted as ignored instead of silently changing the list's meaning.
	if result.Entries != 5 || result.Ignored != 2 {
		t.Fatalf("entries = %d ignored = %d, want 5/2", result.Entries, result.Ignored)
	}
	payload, total, err := EncodeSource(result.Rules)
	if err != nil {
		t.Fatal(err)
	}
	if total != result.Entries {
		t.Fatalf("canonical payload holds %d entries, want %d", total, result.Entries)
	}
	if _, err := DecodeSource(payload); err != nil {
		t.Fatalf("canonical payload rejected: %v", err)
	}
}

func TestDecodeSourceRejectsPartialOrEmptyCache(t *testing.T) {
	for _, bad := range []string{`{"rule_set":["other"]}`, `{"domain":[]}`, `{"domain":"x","invert":true}`, `{"ip_cidr":["invalid"]}`, `{"domain_regex":"["}`, `{"domain":[false]}`, `null`} {
		body := []byte(`{"version":3,"rules":[{"domain":["valid.test"]},` + bad + `]}`)
		imported, err := ParseSubscription(body)
		if err != nil || imported.Ignored != 1 {
			t.Fatalf("provider handling %s: %+v %v", bad, imported, err)
		}
		if _, err := DecodeSource(body); err == nil {
			t.Fatalf("partially loaded damaged cache %s", bad)
		}
	}
	if _, err := DecodeSource([]byte(`{"version":3,"rules":[]}`)); err == nil {
		t.Fatal("accepted empty source")
	}
	if _, _, err := EncodeSource(nil); err == nil {
		t.Fatal("encoded empty source")
	}
	legacy, err := DecodeSource([]byte(`{"version":1,"rules":[{"domain":"legacy.example"}]}`))
	if err != nil || len(legacy) != 1 || !reflect.DeepEqual(legacy[0]["domain"], []string{"legacy.example"}) {
		t.Fatal(legacy, err)
	}
}

func TestParseClashProviderSubscription(t *testing.T) {
	body := []byte("# a comment\npayload:\n  - '+.steamcommunity.com'\n  - 'example.com'\n" +
		"  - DOMAIN-SUFFIX,steampowered.com\n  - DOMAIN-KEYWORD,steam\n" +
		"  - IP-CIDR,203.0.113.0/24,no-resolve\n  - GEOSITE,games\n  - ''\n")
	result, err := ParseSubscription(body)
	if err != nil {
		t.Fatal(err)
	}
	if result.Format != RuleSetFormatClashProvider {
		t.Fatalf("format = %q", result.Format)
	}
	if result.Entries != 5 || result.Ignored != 1 {
		t.Fatalf("entries = %d ignored = %d, want 5/1", result.Entries, result.Ignored)
	}
	payload, _, err := EncodeSource(result.Rules)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Rules []map[string]any `json:"rules"`
	}
	if err := json.Unmarshal(payload, &document); err != nil {
		t.Fatal(err)
	}
	merged := map[string][]string{}
	for _, rule := range document.Rules {
		for kind, raw := range rule {
			for _, value := range raw.([]any) {
				merged[kind] = append(merged[kind], value.(string))
			}
		}
	}
	want := map[string][]string{
		"domain":         {"example.com", "steamcommunity.com"},
		"domain_suffix":  {".steamcommunity.com", "steampowered.com"},
		"domain_keyword": {"steam"},
		"ip_cidr":        {"203.0.113.0/24"},
	}
	if !reflect.DeepEqual(merged, want) {
		t.Fatalf("canonical entries = %#v, want %#v", merged, want)
	}
}

func TestCanonicalPayloadIsStableAcrossProviderReordering(t *testing.T) {
	first, _, err := EncodeSource([]SourceRule{
		{"domain_suffix": []string{".a.example", ".b.example"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := EncodeSource([]SourceRule{
		{"domain_suffix": []string{".b.example"}},
		{"domain_suffix": []string{".a.example"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatalf("reordered provider produced a different payload:\n%s\n%s", first, second)
	}
}

func TestParseSingBoxSourceSubscriptionRejectsUnsupportedConditions(t *testing.T) {
	// An `invert` flag reverses the rule's meaning; stripping it would turn a
	// negation into a positive match. The whole rule must be rejected.
	result, err := ParseSubscription([]byte(
		`{"version":3,"rules":[{"domain":["example.com"],"invert":true}]}`))
	if err == nil {
		t.Fatalf("inverted rule accepted: %#v", result)
	}
	result, err = ParseSubscription([]byte(
		`{"version":3,"rules":[{"domain":["example.com"]},{"domain":["safe.example"],"port":[443]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.Entries != 1 || result.Ignored != 1 {
		t.Fatalf("entries = %d ignored = %d, want 1/1", result.Entries, result.Ignored)
	}
}

func TestParseSingBoxSourceSubscriptionToleratesEmptyIPCIDRArray(t *testing.T) {
	result, err := ParseSubscription([]byte(
		`{"version":3,"rules":[{"domain":["example.com"],"ip_cidr":[]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.Entries != 1 || result.Ignored != 0 {
		t.Fatalf("entries = %d ignored = %d, want 1/0", result.Entries, result.Ignored)
	}
}
