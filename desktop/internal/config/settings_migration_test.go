package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateLegacySettingsPreservesSemantics(t *testing.T) {
	payload, err := json.Marshal(map[string]any{
		"run_mode":                      "tun",
		"selected_adapters":             []string{"以太网", "WLAN"},
		"socks_port":                    12080,
		"http_port":                     12081,
		"weighted_scheduler":            true,
		"close_to_tray":                 false,
		"system_proxy_takeover":         false,
		"wfp_strict_route":              false,
		"force_tun_connectivity_bypass": true,
		"blocked_domain_bypass":         true,
		"blocked_domain_expiry":         false,
		"dns_server":                    "1.1.1.1",
		"doh_provider":                  "google",
		"nic_bandwidth_limits":          map[string]int{"WLAN": 3},
		"routing_rules": []map[string]any{
			{"process_name": []string{"a.exe", "b.exe"}, "outbound": "aggregation"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := DecodeLegacy(payload)
	if err != nil {
		t.Fatal(err)
	}
	if settings.Mode != "tun" || settings.SOCKSPort != 12080 || settings.HTTPPort != 12081 {
		t.Fatalf("core settings not migrated: %#v", settings)
	}
	if !settings.Weighted || settings.StrictRoute || settings.CloseToTray || settings.SystemProxyTakeover || !settings.ForceTUNBypass ||
		!settings.BlockedDomainBypass || settings.BlockedDomainExpiry {
		t.Fatalf("boolean semantics not migrated: %#v", settings)
	}
	if settings.DNSServer != "1.1.1.1" || settings.DNSPolicy != "google" ||
		settings.DNSEgressMode != DNSEgressAuto || settings.AdapterWeights["WLAN"] != 3 {
		t.Fatalf("network settings not migrated: %#v", settings)
	}
	if len(settings.RoutingRules) != 2 || settings.RoutingRules[0].Value != "a.exe" || settings.RoutingRules[1].Value != "b.exe" {
		t.Fatalf("multi-value routing rules were not preserved: %#v", settings.RoutingRules)
	}
}

func TestLegacyMigrationRollbackRestoresNewSettings(t *testing.T) {
	dataDir := t.TempDir()
	homeDir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dataDir)
	t.Setenv("USERPROFILE", homeDir)
	legacyDir := filepath.Join(homeDir, ".hypomux")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "config.json"), []byte(`{
	  "run_mode": "tun",
	  "socks_port": 13080,
	  "http_port": 13081,
	  "dns_server": "223.5.5.5",
	  "doh_provider": "auto"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	service := New()
	current := service.Get()
	current.SOCKSPort = 14080
	current.HTTPPort = 14081
	if _, err := service.seedProfile(current); err != nil {
		t.Fatal(err)
	}
	if _, err := service.MigrateLegacy(nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateFields(Settings{DisableExternalControl: true}, []string{"disable_external_control"}); err != nil {
		t.Fatal(err)
	}
	service = New()
	if status := service.MigrationStatus(); !status.Applied || status.BackupPath == "" {
		t.Fatal("restart lost the rollback target", status)
	}
	restored, err := service.RollbackLegacyMigration(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if restored.SOCKSPort != 14080 || restored.HTTPPort != 14081 || !restored.DisableExternalControl {
		t.Fatalf("rollback did not restore current settings: %#v", restored)
	}
	if New().MigrationStatus().Applied {
		t.Fatal("rollback was offered again after restart")
	}
}

func TestMigrationPreservesRollbackOnReadFailureAndRejectsChangedBackup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := New()
	if _, err := service.UpdateFields(Settings{HTTPPort: 12345}, []string{"http_port"}); err != nil {
		t.Fatal(err)
	}
	legacy, _ := legacyConfigPath()
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte(`{"http_port": 23456}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.MigrateLegacy(nil, nil); err != nil {
		t.Fatal(err)
	}
	before := service.MigrationStatus()
	path := service.path
	service.path = t.TempDir()
	if _, err := service.MigrateLegacy(nil, nil); err == nil || service.MigrationStatus() != before {
		t.Fatal("migration advanced without a readable previous profile")
	}
	service.path = path
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(before.BackupPath, []byte(`{"http_port": 12346}`), 0600); err != nil {
		t.Fatal(err)
	}
	service = New()
	if _, err := service.RollbackLegacyMigration(nil, nil); err == nil {
		t.Fatal("accepted a modified backup")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(data, after) || service.Cached().HTTPPort != 23456 || !service.MigrationStatus().Applied {
		t.Fatal("failed rollback changed the profile", err)
	}
}

func TestAutomaticMigrationPersistsEvenWithDefaultValues(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	legacy, _ := legacyConfigPath()
	if err := os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	first := New()
	second := New()
	if !first.MigrationStatus().Applied || !second.MigrationStatus().Applied {
		t.Fatal("lost migration to defaults")
	}
	if _, err := second.RollbackLegacyMigration(nil, nil); err != nil {
		t.Fatal(err)
	}
	if New().MigrationStatus().Applied {
		t.Fatal("metadata-only rollback was not persisted")
	}
}

func TestRejectInvalidMigrationSources(t *testing.T) {
	for _, input := range []string{"null", `{"socks_port":"oops"}`, `{"selected_adapters":["one",2]}`} {
		if _, err := DecodeLegacy([]byte(input)); err == nil {
			t.Errorf("accepted invalid legacy profile %s", input)
		}
	}
	if _, err := decodeProfile([]byte("null")); err == nil {
		t.Fatal("null profile silently loaded defaults")
	}
}

func TestSettingsUpdateDefaultsMissingDNSEgressMode(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := New()
	next := service.Get()
	next.DNSEgressMode = ""
	updated, err := service.seedProfile(next)
	if err != nil {
		t.Fatal(err)
	}
	if updated.DNSEgressMode != DNSEgressAuto {
		t.Fatalf("missing DNS egress mode was not migrated to auto: %#v", updated)
	}
}
