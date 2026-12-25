package config

import (
	"testing"
)

func settingsWithAdapterDNS(dns []AdapterDNSConfig) Profile {
	settings := Defaults()
	settings.AdapterDNS = dns
	return settings
}

func TestAdapterDNSSettingsNormalizeAndValidate(t *testing.T) {
	settings := settingsWithAdapterDNS([]AdapterDNSConfig{{
		AdapterID: "wifi-guid",
		Domains:   []string{" CORP.LOCAL.", "corp.local", "  ", "intranet.example"},
		Servers:   []string{"192.0.2.53", " 192.0.2.53 ", "192.0.2.54"},
	}})
	if err := Validate(settings); err != nil {
		t.Fatal(err)
	}
	saved := normalizeAdapterDNS(settings.AdapterDNS)
	if len(saved) != 1 || len(saved[0].Domains) != 2 || saved[0].Domains[0] != "corp.local" {
		t.Fatalf("domains = %+v", saved)
	}
	if len(saved[0].Servers) != 2 || saved[0].Servers[0] != "192.0.2.53" || saved[0].Servers[1] != "192.0.2.54" {
		t.Fatalf("servers = %+v", saved)
	}

	// One list without the other is rejected: a half entry would silently
	// resolve its domains through the public pool.
	if err := Validate(settingsWithAdapterDNS([]AdapterDNSConfig{{AdapterID: "wifi", Domains: []string{"corp.local"}}})); err == nil {
		t.Fatal("accepted domains without servers")
	}
	if err := Validate(settingsWithAdapterDNS([]AdapterDNSConfig{{AdapterID: "wifi", Servers: []string{"192.0.2.53"}}})); err == nil {
		t.Fatal("accepted servers without domains")
	}
	if err := Validate(settingsWithAdapterDNS([]AdapterDNSConfig{{Domains: []string{"corp.local"}, Servers: []string{"192.0.2.53"}}})); err == nil {
		t.Fatal("accepted an entry without an adapter id")
	}
	for _, address := range []string{"", "0.0.0.0", "224.0.0.1", "fe80::1", "192.0.2.53:53", "dns.corp.local"} {
		bad := settingsWithAdapterDNS([]AdapterDNSConfig{{AdapterID: "wifi", Domains: []string{"corp.local"}, Servers: []string{address}}})
		if err := Validate(bad); err == nil {
			t.Errorf("accepted adapter DNS %q", address)
		}
	}
	for _, domain := range []string{"https://corp.local", "corp.local/path", "-bad.local", "bad..local"} {
		bad := settingsWithAdapterDNS([]AdapterDNSConfig{{AdapterID: "wifi", Domains: []string{domain}, Servers: []string{"192.0.2.53"}}})
		if err := Validate(bad); err == nil {
			t.Errorf("accepted adapter domain %q", domain)
		}
	}
	// normalizeAdapterDNS drops unusable entries and orders by adapter id.
	cleaned := normalizeAdapterDNS([]AdapterDNSConfig{
		{AdapterID: "z-guid", Domains: []string{"b.local"}, Servers: []string{"192.0.2.53"}},
		{AdapterID: "", Domains: []string{"x.local"}, Servers: []string{"192.0.2.53"}},
		{AdapterID: "a-guid", Domains: []string{"a.local"}, Servers: []string{"192.0.2.53"}},
		{AdapterID: "half-guid", Domains: []string{"half.local"}, Servers: nil},
	})
	if len(cleaned) != 2 || cleaned[0].AdapterID != "a-guid" || cleaned[1].AdapterID != "z-guid" {
		t.Fatalf("cleaned = %+v", cleaned)
	}
	// Clearing the table entirely stays valid.
	if err := Validate(Defaults()); err != nil {
		t.Fatalf("empty table rejected: %v", err)
	}
}

func TestAdapterDNSFieldUpdatePersistsNormalizedTable(t *testing.T) {
	dir := t.TempDir()
	store := Open(dir, Autostart{})
	updated, err := store.UpdateFields(Settings{AdapterDNS: []AdapterDNSConfig{{
		AdapterID: " wifi-guid ",
		Domains:   []string{" Corp.LOCAL. ", "corp.local"},
		Servers:   []string{" 192.0.2.53 "},
	}}}, []string{"adapter_dns"})
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.AdapterDNS) != 1 || updated.AdapterDNS[0].AdapterID != "wifi-guid" ||
		len(updated.AdapterDNS[0].Domains) != 1 || updated.AdapterDNS[0].Domains[0] != "corp.local" ||
		len(updated.AdapterDNS[0].Servers) != 1 || updated.AdapterDNS[0].Servers[0] != "192.0.2.53" {
		t.Fatalf("updated = %+v", updated.AdapterDNS)
	}
	reloaded := Open(dir, Autostart{})
	if got := reloaded.Current().AdapterDNS; len(got) != 1 || got[0].AdapterID != "wifi-guid" {
		t.Fatalf("reloaded = %+v", got)
	}
	// A half entry is rejected and never persists.
	if _, err := store.UpdateFields(Settings{AdapterDNS: []AdapterDNSConfig{{AdapterID: "wifi-guid", Domains: []string{"corp.local"}}}}, []string{"adapter_dns"}); err == nil {
		t.Fatal("accepted a half-filled split-DNS entry")
	}
	// Clearing restores the omitted form.
	cleared, err := store.UpdateFields(Settings{AdapterDNS: []AdapterDNSConfig{}}, []string{"adapter_dns"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cleared.AdapterDNS) != 0 {
		t.Fatalf("cleared = %+v", cleared.AdapterDNS)
	}
}
