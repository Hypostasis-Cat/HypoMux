package routing

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuleSetLookup(t *testing.T) {
	manual := []Rule{{MatchType: MatchDomain, Value: "login.example", Outbound: OutboundReject, Priority: 2},
		{MatchType: MatchIP, Value: "192.0.2.1/32", Outbound: "aggregation", Priority: 0}}
	sets := []RuleSet{{ID: "one", Name: "one", Outbound: "direct", Priority: 3}, {ID: "two", Name: "two", Outbound: "aggregation", Priority: 1}}
	sources := Sources{"one": {{"domain_suffix": {".example"}, "domain_regex": {"^host[0-9]+[.]org$"}, "domain_keyword": {"needle"}, "ip_cidr": {"192.0.2.0/24"}}}, "two": {{"domain": {"login.example"}}}}
	for _, tc := range []struct {
		input, want string
		total       int
	}{
		{"LOGIN.example.", "direct", 2}, {"example", "aggregation", 0}, {"foo.needle.org", "direct", 1}, {"host3.org", "direct", 1}, {"192.0.2.3", "direct", 1}, {"notexample", "aggregation", 0},
	} {
		got, err := LookupDestination(tc.input, manual, sets, sources, "aggregation")
		if err != nil || got.Outbound != tc.want || len(got.Matches) != tc.total {
			t.Fatal(tc, got, err)
		}
	}
	sets[0].ManualFirst = true
	for input, want := range map[string]string{"login.example": OutboundReject, "192.0.2.1": "aggregation"} {
		got, err := LookupDestination(input, manual, sets, sources, "aggregation")
		if err != nil || got.Outbound != want || got.Winner != "" || got.Manual == "" {
			t.Fatal(input, got, err)
		}
	}
	if _, err := LookupDestination("https://test.example/path", nil, nil, nil, "direct"); err == nil {
		t.Fatal("URL accepted")
	}
}

func TestRuleSetCompileCopiesOnlyReorderedOverlaps(t *testing.T) {
	sets := []RuleSet{{ID: "a", Outbound: "direct", Priority: 3}, {ID: "b", Outbound: "aggregation", Priority: 1}}
	sources := Sources{"a": {{"domain": {"a.example"}}}, "b": {{"domain": {"b.example"}}}}
	_, files, err := Compile("rules", nil, sets, sources, nil, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	var pinned Manifest
	_, low := BindingPath("rules", sets[1])
	for _, f := range files {
		if f.Path == low && strings.Contains(string(f.Data), "a.example") {
			t.Fatal("duplicated already earlier source")
		}
		if filepath.Base(f.Path) == ManifestName {
			if err = json.Unmarshal(f.Data, &pinned); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(pinned.ExternalOrder) != 2 {
		t.Fatal("missing pinned order")
	}
	sets[1].Priority = 4
	_, files, err = Compile("rules", nil, sets, sources, nil, true, &pinned)
	if err != nil {
		t.Fatal(err)
	}
	_, high := BindingPath("rules", sets[0])
	for _, f := range files {
		if f.Path == high && strings.Contains(string(f.Data), "b.example") {
			return
		}
	}
	t.Fatal("hot reordering lost its exception")
}

func TestRuleSetIncrementalMatchesFullPlan(t *testing.T) {
	sets := []RuleSet{
		{ID: "one", Name: "A", Priority: 10, Outbound: "direct"},
		{ID: "two", Name: "B", Priority: 20, Outbound: "aggregation"},
		{ID: "three", Name: "C", Priority: 30, Outbound: "reject"},
	}
	manual := []Rule{{MatchType: MatchDomain, Value: "login.example", Priority: 1, Outbound: "reject"}}
	sources := Sources{}
	for _, s := range sets {
		sources[s.ID] = []SourceRule{{"domain": {s.ID + ".example"}}}
	}
	_, base, err := Compile("x", manual, sets, sources, nil, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(base[len(base)-1].Data, &m); err != nil {
		t.Fatal(err)
	}
	compile := func() map[string]string {
		_, files, err := Compile("x", manual, sets, sources, nil, true, &m)
		if err != nil {
			t.Fatal(err)
		}
		result := map[string]string{}
		for _, f := range files {
			result[f.Path] = string(f.Data)
		}
		return result
	}
	for i, pri := range []int{10, 40, 50, 60} {
		sets[0].Priority = pri
		sets[0].ManualFirst = i == 2
		if i == 3 {
			m.ExternalOrder = nil
		}
		before := compile()
		sources["one"] = []SourceRule{{"domain": {"changed" + string(rune('a'+i)) + ".example"}}}
		delta, err := CompileSourceChange("x", manual, sets, sources, m, "one")
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 && len(delta) != 1 {
			t.Fatal("unnecessary recompile", len(delta))
		}
		if i != 0 && len(delta) != 3 {
			t.Fatal("missed dependency", len(delta))
		}
		for _, f := range delta {
			before[f.Path] = string(f.Data)
		}
		for path, want := range compile() {
			if before[path] != want {
				t.Fatal(i, path)
			}
		}
	}
}
