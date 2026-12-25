package config

import (
	"bytes"
	"os"
	"slices"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestPinIdentitiesKeepsOriginalAndTracksOnlyTheOriginalDevice(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := New()
	original := []byte(`{"mode":"proxy","selected_adapter_ids":["Wi-Fi","missing"],"allowed_adapter_ids":["LAN"],"adapter_weights":{"Wi-Fi":7,"missing":9},"dns_adapter_id":"wi-fi","adapter_dns":[{"adapter_id":"Wi-Fi","domains":["corp.local"],"servers":["192.0.2.53"]}],"legacy_only":true}`)
	if err := os.WriteFile(cfg.path, original, 0600); err != nil {
		t.Fatal(err)
	}
	cfg = New()
	if err := cfg.StartupError(); err != nil {
		t.Fatal(err)
	}
	const wifi = "{1136C882-A9E6-4439-AD6B-05F0CB514AA1}"
	const lan = "{6136C882-A9E6-4439-AD6B-05F0CB514AAB}"
	if err := cfg.PinIdentities(map[int]adapters.Metadata{
		1: {StableID: wifi, Alias: "Wi-Fi"}, 11: {StableID: wifi, Alias: "Wi-Fi"}, 2: {StableID: lan, Alias: "LAN"},
	}); err != nil {
		t.Fatal(err)
	}
	reloaded := New()
	current := reloaded.Cached()
	if !slices.Equal(current.SelectedAdapterIDs, []string{wifi, "missing"}) || !slices.Contains(current.AllowedAdapterIDs, lan) || current.DNSAdapterID != wifi || current.AdapterWeights[wifi] != 7 || current.AdapterWeights["missing"] != 9 {
		t.Fatalf("incomplete migration: %+v", current)
	}
	if len(current.AdapterDNS) != 1 || current.AdapterDNS[0].AdapterID != wifi ||
		!slices.Equal(current.AdapterDNS[0].Domains, []string{"corp.local"}) ||
		!slices.Equal(current.AdapterDNS[0].Servers, []string{"192.0.2.53"}) {
		t.Fatalf("split DNS identity not migrated: %+v", current.AdapterDNS)
	}
	if err := reloaded.PinIdentities(map[int]adapters.Metadata{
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
	x := Profile{Settings: Settings{
		SelectedAdapterIDs: []string{"LAN", "wifi-2", "{pinned}"},
		AllowedAdapterIDs:  []string{"LAN", "WiFi-2"},
		DefaultOutbound:    "nic_LAN",
		AdapterWeights:     map[string]int{"LAN": 5, "{1}": 9},
		AdapterDNS: []AdapterDNSConfig{
			{AdapterID: "LAN", Domains: []string{"corp.local"}, Servers: []string{"192.0.2.53"}},
			{AdapterID: "{1}", Domains: []string{"CORP.LOCAL.", "intranet.example"}, Servers: []string{"192.0.2.53", "192.0.2.54"}},
			{AdapterID: "wifi-2", Domains: []string{"lab.local"}, Servers: []string{"192.0.2.55"}},
		},
	},
		RoutingRules: []routing.Rule{{Disabled: true, Outbound: "nic_LAN"}, {Outbound: "nic_ethernet"}, {Outbound: "nic_wifi-2"}},
		RuleSets:     []routing.RuleSet{{Outbound: "nic_LAN"}},
	}
	resolveAdapterAliases(&x, map[int]adapters.Metadata{1: {Alias: "LAN", StableID: "{1}"}, 2: {Alias: "WiFi-2", StableID: "{2}"}, 3: {Alias: "wifi-2", StableID: "{3}"}, 4: {Alias: "{pinned}", StableID: "{4}"}})
	if !slices.Equal(x.SelectedAdapterIDs, []string{"{1}", "wifi-2", "{pinned}"}) || x.AdapterWeights["{1}"] != 9 || x.DefaultOutbound != "nic_{1}" || x.RoutingRules[0].Outbound != "nic_{1}" || x.RoutingRules[1].Outbound != "nic_ethernet" || x.RoutingRules[2].Outbound != "nic_wifi-2" || x.RuleSets[0].Outbound != "nic_{1}" {
		t.Fatalf("unsafe alias resolution: %+v", x)
	}
	// Split-DNS entries follow the same identity as the selected adapters, and
	// entries that collapse onto one adapter merge instead of duplicating rows.
	byID := map[string]AdapterDNSConfig{}
	for _, entry := range x.AdapterDNS {
		byID[entry.AdapterID] = entry
	}
	if len(x.AdapterDNS) != 2 || byID["{1}"].AdapterID == "" || byID["wifi-2"].AdapterID == "" {
		t.Fatalf("split DNS aliases not resolved: %+v", x.AdapterDNS)
	}
	if !slices.Equal(byID["{1}"].Domains, []string{"corp.local", "intranet.example"}) ||
		!slices.Equal(byID["{1}"].Servers, []string{"192.0.2.53", "192.0.2.54"}) {
		t.Fatalf("split DNS entries did not merge: %+v", byID["{1}"])
	}
}
