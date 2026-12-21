package config

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestExternalRuleSetsRoundTripThroughSettings(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := New()
	sets := []routing.RuleSet{{
		ID:       "11111111-1111-4111-8111-111111111111",
		Name:     "Steam",
		URL:      "https://rules.example.test/steam.yaml",
		Outbound: "nic_wifi",
		Priority: 40,
	}}
	state := settings.Routing()
	state.Sets = sets
	if err := settings.CommitRouting(&state); err != nil {
		t.Fatal(err)
	}
	reloaded := New().Get().RuleSets
	if len(reloaded) != 1 {
		t.Fatalf("rule sets did not persist: %#v", reloaded)
	}
	if reloaded[0].Name != "Steam" || reloaded[0].URL != "https://rules.example.test/steam.yaml" ||
		reloaded[0].Outbound != "nic_wifi" || reloaded[0].Priority != 40 {
		t.Fatalf("rule set fields lost: %#v", reloaded[0])
	}
}

func TestExternalRuleSetsDefaultToEmptyAfterReload(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := New()
	if _, err := settings.UpdateFields(settings.Current(), []string{"language"}); err != nil {
		t.Fatal(err)
	}
	reloaded := New()
	if reloaded.StartupError() != nil {
		t.Fatal(reloaded.StartupError())
	}
	if got := reloaded.Get().RuleSets; len(got) != 0 {
		t.Fatalf("settings without rule_sets loaded %d entries", len(got))
	}
}

func TestValidateSettingsRejectsUnsafeExternalRuleSets(t *testing.T) {
	valid := routing.RuleSet{
		ID: "11111111-1111-4111-8111-111111111111", Name: "Steam",
		URL: "https://rules.example.test/steam.yaml", Outbound: "direct",
	}
	settingsWith := func(set routing.RuleSet) Profile {
		settings := Defaults()
		settings.RuleSets = []routing.RuleSet{set}
		return settings
	}
	if err := Validate(settingsWith(valid)); err != nil {
		t.Fatalf("valid rule set rejected: %v", err)
	}
	for name, mutate := range map[string]func(*routing.RuleSet){
		"明文地址":   func(set *routing.RuleSet) { set.URL = "http://rules.example.test/steam.yaml" },
		"缺少协议":   func(set *routing.RuleSet) { set.URL = "rules.example.test/steam.yaml" },
		"带凭据地址":  func(set *routing.RuleSet) { set.URL = "https://user:pass@rules.example.test/steam.yaml" },
		"未知出口":   func(set *routing.RuleSet) { set.Outbound = "everything" },
		"空标识":    func(set *routing.RuleSet) { set.ID = "" },
		"空名称":    func(set *routing.RuleSet) { set.Name = "" },
		"超范围优先级": func(set *routing.RuleSet) { set.Priority = 1000 },
	} {
		t.Run(name, func(t *testing.T) {
			candidate := valid
			mutate(&candidate)
			if err := Validate(settingsWith(candidate)); err == nil {
				t.Fatalf("accepted unsafe rule set: %#v", candidate)
			}
		})
	}
}

func TestValidateSettingsRejectsDuplicateAndOversizedRuleSetLists(t *testing.T) {
	settings := Defaults()
	settings.RuleSets = []routing.RuleSet{
		{ID: "same", Name: "A", URL: "https://a.example.test/a.json", Outbound: "direct"},
		{ID: "same", Name: "B", URL: "https://b.example.test/b.json", Outbound: "aggregation"},
	}
	if err := Validate(settings); err == nil {
		t.Fatal("accepted duplicated rule set id")
	}

	settings = Defaults()
	for index := 0; index <= routing.RuleSetMaxCount; index++ {
		settings.RuleSets = append(settings.RuleSets, routing.RuleSet{
			ID: string(rune('a'+index)) + "-unique", Name: "list",
			URL: "https://a.example.test/a.json", Outbound: "direct",
		})
	}
	if err := Validate(settings); err == nil {
		t.Fatalf("accepted more than %d rule sets", routing.RuleSetMaxCount)
	}
}

func TestValidateRuleSetOutboundsRejectsUnavailableAdapter(t *testing.T) {
	sets := []routing.RuleSet{{
		ID: "one", Name: "Steam", URL: "https://a.example.test/a.json", Outbound: "nic_WLAN",
	}}
	if err := routing.ValidateRuleSetOutbounds(sets, []adapters.View{{ID: "WLAN", Selected: false, Operational: true}}); err == nil {
		t.Fatal("expected an unselected outbound to be rejected")
	}
	if err := routing.ValidateRuleSetOutbounds(sets, []adapters.View{{ID: "WLAN", Selected: true, Operational: true}}); err != nil {
		t.Fatalf("selected outbound was rejected: %v", err)
	}
	sets[0].Disabled = true
	if err := routing.ValidateRuleSetOutbounds(sets, nil); err != nil {
		t.Fatalf("a disabled rule set must not block startup: %v", err)
	}
}

func TestCloneSettingsDeepCopiesRuleSets(t *testing.T) {
	settings := Defaults()
	settings.RuleSets = []routing.RuleSet{{ID: "one", Name: "Steam", URL: "https://a.example.test/a.json", Outbound: "direct"}}
	clone := Clone(settings)
	clone.RuleSets[0].Name = "Renamed"
	if settings.RuleSets[0].Name != "Steam" {
		t.Fatalf("clone shares the rule set slice: %#v", settings.RuleSets)
	}
}
