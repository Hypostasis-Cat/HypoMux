package adapters

import (
	"slices"
	"strings"
	"testing"
)

func TestDuplicateAdapterSourcesAreActionable(t *testing.T) {
	adapters := []View{
		{Name: "Ethernet", IfIndex: 7, Address: "172.22.63.37"},
		{Name: "WLAN", IfIndex: 9, Address: "172.22.63.37"},
	}
	err := ValidateSources(adapters)
	if err == nil || !strings.Contains(err.Error(), "Ethernet") || !strings.Contains(err.Error(), "WLAN") || !strings.Contains(err.Error(), "172.22.63.37") {
		t.Fatalf("missing conflict detail: %v", err)
	}
	if err := ValidateSources(adapters[:1]); err != nil {
		t.Fatal(err)
	}
	adapters[1].Address = "172.22.63.38"
	if err := ValidateSources(adapters); err != nil {
		t.Fatal(err)
	}
	adapters[0].SourceIPv6 = "2001:db8::1"
	adapters[1].SourceIPv6 = "2001:db8:0:0::1"
	if err := ValidateSources(adapters); err == nil {
		t.Fatal("equivalent IPv6 sources accepted")
	}
}

func TestSelectionSurvivesChangingInventory(t *testing.T) {
	p := Preferences{Selected: []string{"a", "missing"}, Allowed: []string{"b"}, Weights: map[string]int{"a": 5, "missing": 77}}
	inventory := []View{{ID: "b"}, {ID: "a", DNSServers: []string{"192.0.2.2"}}}
	rows := p.Apply(inventory)
	if rows[0].Selected || !rows[0].Allowed || rows[0].Weight != WeightDefault || !rows[1].Selected || !rows[1].Allowed || rows[1].Weight != 5 {
		t.Fatal("preferences followed row order", rows)
	}
	rows[1].Selected, rows[1].Weight, rows[1].DNSServers[0] = false, 8, "192.0.2.3"
	rows[0].Selected = true
	selected, weights, err := p.Selection(rows)
	if err != nil || !slices.Equal(selected, []string{"b", "missing"}) || weights["missing"] != 77 || weights["a"] != 8 {
		t.Fatal(selected, weights, err)
	}
	if inventory[1].DNSServers[0] != "192.0.2.2" || inventory[1].Weight != 0 || p.Weights["a"] != 5 {
		t.Fatal("edit mutated its source")
	}
}

func TestMappedAddressIsNotASecondSource(t *testing.T) {
	if ValidateSources([]View{{Address: "192.0.2.8"}, {SourceIPv6: "::ffff:192.0.2.8"}}) == nil {
		t.Fatal("duplicate source IP accepted")
	}
}
