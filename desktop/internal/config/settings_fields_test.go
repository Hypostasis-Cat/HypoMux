package config

import (
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestUpdateChannelPersistsAndDefaultsSafely(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	s := New()
	if s.Get().UpdateChannel != "stable" {
		t.Fatal("fresh installs must use stable")
	}
	before := s.Get()
	if _, err := s.UpdateFields(Settings{UpdateChannel: "preview"}, []string{"update_channel"}); err != nil {
		t.Fatal(err)
	}
	if New().Get().UpdateChannel != "preview" {
		t.Fatal("channel not persisted")
	}
	if _, err := s.UpdateFields(Settings{UpdateChannel: "beta"}, []string{"update_channel"}); err == nil {
		t.Fatal("invalid channel accepted")
	}
	if s.Get().UpdateChannel != "preview" {
		t.Fatal("rejected channel changed state")
	}
	before.UpdateChannel = "" // Full replacements from older bindings preserve the preference.
	if got, err := s.UpdateFields(before.Settings, []string{"update_channel"}); err != nil || got.UpdateChannel != "preview" {
		t.Fatalf("legacy update lost channel: %+v %v", got, err)
	}
	if _, err := s.UpdateFields(Settings{UpdateChannel: "stable"}, []string{"update_channel"}); err != nil {
		t.Fatal(err)
	}
	if New().Get().UpdateChannel != "stable" {
		t.Fatal("switching back not persisted")
	}
	// Old or corrupted channel values must never opt users into prereleases.
	for _, data := range []string{`{}`, `{"update_channel":"unknown"}`} {
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if New().Get().UpdateChannel != "stable" {
			t.Fatal("legacy channel did not default to stable")
		}
	}
}

func TestPrimaryDNSPatchDoesNotDependOnFieldOrder(t *testing.T) {
	for _, fields := range [][]string{{"dns_server", "dns_servers"}, {"dns_servers", "dns_server"}} {
		s := Open(t.TempDir(), Autostart{})
		before := s.Revisions()
		input := Settings{DNSServer: "2001:db8::1", DNSServers: []string{"2001:db8::2", "192.0.2.53"}}
		if _, err := s.UpdateFields(input, fields); err == nil || s.Revisions() != before {
			t.Fatal("accepted conflicting addresses", err)
		}
		input.DNSServers[0] = "2001:0db8:0:0:0:0:0:1"
		result, err := s.UpdateFields(input, fields)
		if err != nil || len(result.DNSServers) != 2 || result.DNSServer != "2001:db8::1" || result.DNSServer != result.DNSServers[0] {
			t.Fatal(result, err)
		}
	}
}

func TestSettingsFieldUpdatePreservesConcurrentOwners(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := New()
	stale := s.Get()
	current := Clone(stale)
	current.Mode = "proxy"
	current.Strategy = "latency-first"
	current.SelectedAdapterIDs = []string{"new-nic"}
	current.AllowedAdapterIDs = []string{"new-nic"}
	current.AdapterWeights = map[string]int{"new-nic": 7}
	current.RoutingRules = []routing.Rule{{MatchType: "process", Value: "cs2.exe", Outbound: "direct"}}
	current.RoutingMatchOrder = []string{"ip", "domain", "process"}
	current.SteamCDNEnabled = true
	current.DefaultOutbound = "direct"
	current.HTTPPort = 12345
	if _, err := s.seedProfile(current); err != nil {
		t.Fatal(err)
	}
	stale.HideVirtualAdapters = false
	got, err := s.UpdateFields(stale.Settings, []string{"hide_virtual_adapters"})
	if err != nil {
		t.Fatal(err)
	}
	current.HideVirtualAdapters = false
	if !reflect.DeepEqual(got, current.Settings) || !reflect.DeepEqual(s.Cached(), current) {
		t.Fatalf("unrelated owner state overwritten: got %+v, want %+v", got, current)
	}
	if reloaded := New().settings; !reflect.DeepEqual(reloaded, current) {
		t.Fatalf("disk configuration differs: %+v", reloaded)
	}
}

func TestSettingsFieldUpdatesMergeUnderLock(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := New()
	a, b := s.Get(), s.Get()
	a.Language = "en"
	b.HTTPPort = 12345
	var wg sync.WaitGroup
	for _, change := range []struct {
		values Profile
		field  string
	}{{a, "language"}, {b, "http_port"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.UpdateFields(change.values.Settings, []string{change.field}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got := s.Get(); got.Language != "en" || got.HTTPPort != 12345 {
		t.Fatalf("lost concurrent field edit: %+v", got)
	}
}

func TestSettingsFieldUpdateRejectsInvalidOrForeignFieldsAtomically(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := New()
	before := s.Get()
	for _, fields := range [][]string{{"language", "routing_rules"}, {"mode"}, {"strategy"}, {"autostart"}, {"unknown"}, {"http_port"}} {
		next := Clone(before)
		next.Language = "en"
		next.HTTPPort = -1
		if _, err := s.UpdateFields(next.Settings, fields); err == nil {
			t.Fatalf("accepted invalid update: %v", fields)
		}
		if !reflect.DeepEqual(s.Get(), before) {
			t.Fatal("rejected update changed configuration")
		}
	}
	// Use a directory as the target to force a commit failure.
	s.path = t.TempDir()
	next := Clone(before)
	next.Language = "en"
	if _, err := s.UpdateFields(next.Settings, []string{"language"}); err == nil {
		t.Fatal("ignored failed persistence")
	}
	if !reflect.DeepEqual(s.Get(), before) {
		t.Fatal("failed persistence changed memory")
	}
}
