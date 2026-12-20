package services

import (
	"bytes"
	"os"
	"slices"
	"testing"
)

func TestPinIdentitiesKeepsOriginalAndTracksOnlyTheOriginalDevice(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := NewSettingsService()
	original := []byte(`{"mode":"proxy","selected_adapter_ids":["Wi-Fi","missing"],"allowed_adapter_ids":["LAN"],"adapter_weights":{"Wi-Fi":7,"missing":9},"dns_adapter_id":"wi-fi","legacy_only":true}`)
	if err := os.WriteFile(cfg.path, original, 0600); err != nil {
		t.Fatal(err)
	}
	cfg = NewSettingsService()
	if err := cfg.StartupError(); err != nil {
		t.Fatal(err)
	}
	const wifi = "{1136C882-A9E6-4439-AD6B-05F0CB514AA1}"
	const lan = "{6136C882-A9E6-4439-AD6B-05F0CB514AAB}"
	if err := cfg.pinIdentities(map[int]adapterMetadata{
		1: {StableID: wifi, Alias: "Wi-Fi"}, 11: {StableID: wifi, Alias: "Wi-Fi"}, 2: {StableID: lan, Alias: "LAN"},
	}); err != nil {
		t.Fatal(err)
	}
	reloaded := NewSettingsService()
	current := reloaded.Cached()
	if !slices.Equal(current.SelectedAdapterIDs, []string{wifi, "missing"}) || !slices.Contains(current.AllowedAdapterIDs, lan) || current.DNSAdapterID != wifi || current.AdapterWeights[wifi] != 7 || current.AdapterWeights["missing"] != 9 {
		t.Fatalf("incomplete migration: %+v", current)
	}
	if err := reloaded.pinIdentities(map[int]adapterMetadata{
		1: {StableID: lan, Alias: "Wi-Fi"}, 5: {StableID: wifi, Alias: "renamed"},
	}); err != nil {
		t.Fatal(err)
	}
	if reloaded.Cached().DNSAdapterID != wifi {
		t.Fatal("transfer to another device")
	}
	backup, err := os.ReadFile(cfg.path + ".pre-identity")
	if err != nil || !bytes.Equal(backup, original) {
		t.Fatalf("original profile changed: %q, %v", backup, err)
	}
}
func TestPinIdentityAmbiguityAndStoredReferences(t *testing.T) {
	x := AppSettings{
		SelectedAdapterIDs: []string{"LAN", "wifi-2", "{pinned}"},
		AllowedAdapterIDs:  []string{"LAN", "WiFi-2"},
		DefaultOutbound:    "nic_LAN",
		RoutingRules:       []RoutingRule{{Disabled: true, Outbound: "nic_LAN"}, {Outbound: "nic_ethernet"}, {Outbound: "nic_wifi-2"}},
		RuleSets:           []RuleSet{{Outbound: "nic_LAN"}},
		AdapterWeights:     map[string]int{"LAN": 5, "{1}": 9},
	}
	resolveAdapterAliases(&x, map[int]adapterMetadata{1: {Alias: "LAN", StableID: "{1}"}, 2: {Alias: "WiFi-2", StableID: "{2}"}, 3: {Alias: "wifi-2", StableID: "{3}"}, 4: {Alias: "{pinned}", StableID: "{4}"}})
	if !slices.Equal(x.SelectedAdapterIDs, []string{"{1}", "wifi-2", "{pinned}"}) || x.AdapterWeights["{1}"] != 9 || x.DefaultOutbound != "nic_{1}" || x.RoutingRules[0].Outbound != "nic_{1}" || x.RoutingRules[1].Outbound != "nic_ethernet" || x.RoutingRules[2].Outbound != "nic_wifi-2" || x.RuleSets[0].Outbound != "nic_{1}" {
		t.Fatalf("unsafe alias resolution: %+v", x)
	}
}

func TestPoolEditKeepsDisconnectedIntentAndDedicatedEgress(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := NewSettingsService()
	if _, err := cfg.UpdateHome("proxy", true, []string{"a", "offline"}, map[string]int{"a": 5, "offline": 3}); err != nil {
		t.Fatal(err)
	}
	if err := NewAdapterService(cfg).persistSelection("proxy", false, []AdapterView{{ID: "a", Weight: 5}, {ID: "b", Weight: 6, Selected: true}}); err != nil {
		t.Fatal(err)
	}
	x := NewSettingsService().Cached()
	if !slices.Equal(x.SelectedAdapterIDs, []string{"b", "offline"}) || x.AdapterWeights["offline"] != 3 || !slices.Contains(x.AllowedAdapterIDs, "a") || !slices.Contains(x.AllowedAdapterIDs, "b") {
		t.Fatalf("lost intent: %+v", x)
	}
}
