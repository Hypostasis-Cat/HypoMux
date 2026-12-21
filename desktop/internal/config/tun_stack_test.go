package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

func TestTUNStackSettingsRoundTrip(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := New()
	if service.settings.TUNStack != "system" {
		t.Fatal("fresh installs must retain the system stack")
	}
	for _, stack := range []string{"system", "mixed", "gvisor", " MIXED ", ""} {
		next := Defaults()
		next.TUNStack = stack
		saved, err := service.UpdateFields(next.Settings, []string{"tun_stack"})
		if err != nil {
			t.Fatal(err)
		}
		want, _ := NormalizeTUNStack(stack)
		if saved.TUNStack != want || New().settings.TUNStack != want {
			t.Fatalf("stack %q was not normalized and persisted as %q", stack, want)
		}
	}
	before, _ := os.ReadFile(service.path)
	next := Defaults()
	next.TUNStack = "invalid"
	if _, err := service.UpdateFields(next.Settings, []string{"tun_stack"}); err == nil {
		t.Fatal("invalid stack must be rejected")
	}
	after, _ := os.ReadFile(service.path)
	if string(before) != string(after) {
		t.Fatal("invalid stack modified the saved settings")
	}
}

func TestTUNStackLegacySettingsAndRollback(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	fields := map[string]any{}
	data, _ := json.Marshal(Defaults())
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "tun_stack")
	legacy, _ := json.Marshal(fields)
	path := filepath.Join(storage.Directory(), "settings.json")
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	service := New()
	if service.StartupError() != nil || service.settings.TUNStack != "system" {
		t.Fatal("settings without tun_stack must load as system")
	}
	backup := filepath.Join(storage.Directory(), "backup.json")
	if err := os.WriteFile(backup, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	service.migration = MigrationStatus{Applied: true, BackupPath: backup}
	rolledBack, err := service.RollbackLegacyMigration(nil, nil)
	if err != nil || rolledBack.TUNStack != "system" {
		t.Fatalf("legacy rollback = %#v, %v", rolledBack, err)
	}
}
