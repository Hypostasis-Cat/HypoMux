package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

func TestDefaultOutboundSettings(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := New()
	if s.Get().DefaultOutbound != "aggregation" {
		t.Fatal("new installs must default to aggregation")
	}
	legacyUpdate := s.Get()
	for _, outbound := range []string{"direct", "reject", "nic_adapter-one", "aggregation", " direct "} {
		saved, err := s.UpdateFields(Settings{DefaultOutbound: outbound}, []string{"default_outbound"})
		if err != nil {
			t.Fatal(err)
		}
		if saved.DefaultOutbound != strings.TrimSpace(outbound) || New().Get().DefaultOutbound != saved.DefaultOutbound {
			t.Fatalf("outbound did not survive reload: %+v", saved)
		}
	}
	legacyUpdate.DefaultOutbound = ""
	if saved, err := s.UpdateFields(legacyUpdate.Settings, []string{"default_outbound"}); err != nil || saved.DefaultOutbound != "direct" {
		t.Fatalf("old binding erased preference: %+v %v", saved, err)
	}
	before, err := os.ReadFile(s.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"unknown", "system-direct", "nic_", "nic_a\x00b", "nic_" + strings.Repeat("a", 261)} {
		if _, err := s.UpdateFields(Settings{DefaultOutbound: invalid}, []string{"default_outbound"}); err == nil {
			t.Fatalf("invalid outbound accepted: %q", invalid)
		}
	}
	after, _ := os.ReadFile(s.path)
	if string(before) != string(after) || s.Get().DefaultOutbound != "direct" {
		t.Fatal("rejected settings changed saved state")
	}
}

func TestDefaultOutboundLegacySettings(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	path := filepath.Join(storage.Directory(), "settings.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := New()
	if s.StartupError() != nil || s.Get().DefaultOutbound != "aggregation" {
		t.Fatal("old settings must keep aggregation")
	}
	backup := filepath.Join(storage.Directory(), "backup.json")
	if err := os.WriteFile(backup, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	s.migration = MigrationStatus{Applied: true, BackupPath: backup}
	if restored, err := s.RollbackLegacyMigration(nil, nil); err != nil || restored.DefaultOutbound != "aggregation" {
		t.Fatalf("legacy rollback lost default: %+v %v", restored, err)
	}
	if err := os.WriteFile(path, []byte(`{"default_outbound":"unknown"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if New().StartupError() == nil {
		t.Fatal("invalid saved outbound must not silently change traffic routing")
	}
}

func TestDefaultOutboundRequiresSelectedOperationalAdapter(t *testing.T) {
	adapters := []adapters.View{
		{ID: "ready", Selected: true, Operational: true},
		{ID: "disabled", Operational: true},
		{ID: "offline", Selected: true},
	}
	for _, value := range []string{"", "aggregation", "direct", "reject", "nic_ready"} {
		if err := ValidateDefaultOutbound(value, adapters); err != nil {
			t.Errorf("%s: %v", value, err)
		}
	}
	for _, value := range []string{"nic_disabled", "nic_offline", "nic_missing", "invalid"} {
		if err := ValidateDefaultOutbound(value, adapters); err == nil {
			t.Errorf("unavailable outbound accepted: %s", value)
		}
	}
}
