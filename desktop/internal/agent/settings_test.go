package agent

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/app"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestDesktopPreferencesAreScopedAndPatchPresenceIsChecked(t *testing.T) {
	a := testAgent(t, nil)
	state := a.Settings.Routing()
	state.Rules = []routing.Rule{{MatchType: "process", Value: "internal.exe", Outbound: "direct"}}
	state.Sets = []routing.RuleSet{{ID: "set", Name: "Private", URL: "https://example.test/list?token=hidden", Outbound: "direct"}}
	if err := a.Settings.CommitRouting(&state); err != nil {
		t.Fatal(err)
	}
	before, revision := a.Settings.Read()
	read := func(result control.Response) config.Settings {
		t.Helper()
		if result.Error != nil {
			t.Fatal(result.Error)
		}
		for _, key := range []string{"routing_rules", "routing_match_order", "rule_sets", "internal.exe", "token=hidden", "revisions"} {
			if strings.Contains(string(result.Result), key) {
				t.Fatalf("preference response included %s", key)
			}
		}
		var prefs config.Settings
		if err := json.Unmarshal(result.Result, &prefs); err != nil {
			t.Fatal(err)
		}
		return prefs
	}
	if got := read(ask(a, control.Desktop, reqFor(a, "config.get"))); got.HTTPPort != before.HTTPPort {
		t.Fatal(got)
	}
	for _, invalid := range []struct {
		values any
		fields []string
	}{
		{map[string]any{}, []string{"strict_route"}},
		{json.RawMessage(`{"strict_route":true,"strict_route":false}`), []string{"strict_route"}},
		{json.RawMessage(`{"strict_route":true,"STRICT_ROUTE":false}`), []string{"strict_route"}},
		{map[string]any{"strict_route": nil}, []string{"strict_route"}},
		{map[string]any{"strict_route": "false"}, []string{"strict_route"}},
		{map[string]any{"language": "en", "strict_route": false}, []string{"language", "language"}},
		{map[string]any{"language": "en", "routing_rules": []any{}}, []string{"language", "routing_rules"}},
		{map[string]any{"language": "en", "mode": "proxy"}, []string{"language"}},
	} {
		if out := ask(a, control.Desktop, reqFor(a, "config.patch", invalid.values, invalid.fields)); out.Error == nil {
			t.Fatalf("accepted patch %+v", invalid)
		}
	}
	if current, rev := a.Settings.Read(); !reflect.DeepEqual(before, current) || rev != revision {
		t.Fatal("invalid patch persisted")
	}
	prefs := read(ask(a, control.Desktop, reqFor(a, "config.patch", map[string]any{"language": "en", "strict_route": false}, []string{"language", "strict_route"})))
	if prefs.Language != "en" || prefs.StrictRoute {
		t.Fatal(prefs)
	}
	after := config.New().Cached()
	before.Language = "en"
	before.StrictRoute = false
	if !reflect.DeepEqual(before, after) {
		t.Fatal("scoped patch lost unrelated settings after reload")
	}
}

func TestRuleSetChangesRequireTheObservedRevision(t *testing.T) {
	a := testAgent(t, nil)
	query := func(method string, params ...any) app.RuleSetSnapshot {
		t.Helper()
		out := ask(a, control.Desktop, reqFor(a, method, params...))
		var got app.RuleSetSnapshot
		if out.Error != nil || json.Unmarshal(out.Result, &got) != nil || got.Revision == "" || got.Sets == nil {
			t.Fatalf("%s: %s, %v", method, out.Result, out.Error)
		}
		return got
	}
	initial := query("rulesets.snapshot")
	saved := query("rulesets.save", []routing.RuleSet{{Name: "New", URL: "https://example.test/subscription", Outbound: "direct", EntryCount: 500, ContentSHA256: "unverified", ETag: "injected"}}, initial.Revision)
	if len(saved.Sets) != 1 || saved.Sets[0].ID == "" || saved.Revision == initial.Revision || saved.Sets[0].EntryCount != 0 || saved.Sets[0].ContentSHA256 != "" || saved.Sets[0].ETag != "" {
		t.Fatal("client metadata trusted", saved)
	}
	for _, bad := range []control.Request{
		reqFor(a, "rulesets.save", initial.Sets),
		reqFor(a, "rulesets.save", initial.Sets, ""),
		reqFor(a, "rulesets.save", initial.Sets, initial.Revision),
		reqFor(a, "rulesets.refresh", saved.Sets[0].ID, initial.Revision),
	} {
		if out := ask(a, control.Desktop, bad); out.Error == nil {
			t.Fatal("stale write accepted", bad.Method)
		}
	}
	if after := query("rulesets.snapshot"); !reflect.DeepEqual(after, saved) {
		t.Fatal("rejected edit affected the latest snapshot")
	}
	if removed := query("rulesets.save", initial.Sets, saved.Revision); len(removed.Sets) != 0 || removed.Revision == initial.Revision {
		t.Fatal("missed ABA", removed)
	}
}
