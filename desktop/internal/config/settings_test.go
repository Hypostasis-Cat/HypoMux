package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFreshInstallDefaultsDetachOnClose(t *testing.T) {
	settings := Defaults()
	if !settings.CloseToTray {
		t.Fatal("closing a new installation's window must leave Agent running")
	}
	if settings.AutoStartEngine {
		t.Fatal("fresh installs must not start acceleration automatically")
	}
	if !settings.SystemProxyTakeover {
		t.Fatal("fresh installs must preserve automatic Windows system-proxy management")
	}
}

func TestSystemProxyTakeoverPreferencePersists(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := New()
	next := service.Get()
	next.SystemProxyTakeover = false
	if _, err := service.UpdateFields(next.Settings, []string{"system_proxy_takeover"}); err != nil {
		t.Fatal(err)
	}
	reloaded := New()
	if reloaded.Get().SystemProxyTakeover {
		t.Fatal("manual local-proxy mode did not persist")
	}
}

func TestOlderSettingsDefaultToSystemProxyTakeover(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", directory)
	path := filepath.Join(directory, "settings.json")
	legacySettings := []byte(`{
	  "mode": "proxy",
	  "language": "zh",
	  "socks_port": 10800,
	  "http_port": 10801,
	  "dns_server": "223.5.5.5",
	  "dns_policy": "auto"
	}`)
	if err := os.WriteFile(path, legacySettings, 0o600); err != nil {
		t.Fatal(err)
	}
	service := New()
	if !service.Get().SystemProxyTakeover {
		t.Fatal("settings written before system_proxy_takeover existed changed behaviour")
	}
}

func TestAutoStartEngineRequiresLaunchAtStartup(t *testing.T) {
	settings := Defaults()
	settings.AutoStartEngine = true
	if err := Validate(settings); err == nil {
		t.Fatal("automatic acceleration must require launch at startup")
	}
	settings.Autostart = true
	if err := Validate(settings); err != nil {
		t.Fatalf("valid automatic acceleration settings were rejected: %v", err)
	}
}

func TestAutoStartEnginePreferencePersists(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := New()
	next := Defaults()
	next.Autostart = true
	next.AutoStartEngine = true
	if _, err := service.seedProfile(next); err != nil {
		t.Fatal(err)
	}
	reloaded := New()
	if !reloaded.settings.Autostart || !reloaded.settings.AutoStartEngine {
		t.Fatalf("automatic acceleration preference did not persist: %#v", reloaded.settings)
	}
}

func TestSettingsUpdateKeepsMemoryUnchangedWhenDiskCommitFails(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := New()
	before := service.Get()
	occupiedPath := filepath.Join(t.TempDir(), "settings.json")
	if err := os.Mkdir(occupiedPath, 0o755); err != nil {
		t.Fatal(err)
	}
	service.path = occupiedPath
	next := Clone(before)
	next.Language = "en"

	if _, err := service.seedProfile(next); err == nil {
		t.Fatal("disk commit failure was ignored")
	}
	if after := service.Get(); after.Language != before.Language {
		t.Fatalf("memory changed after failed commit: before=%q after=%q", before.Language, after.Language)
	}
}

func TestSettingsLoadFailureBlocksOverwrite(t *testing.T) {
	directory := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", directory)
	path := filepath.Join(directory, "settings.json")
	corrupt := []byte(`{"mode":`)
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	service := New()
	if service.StartupError() == nil {
		t.Fatal("corrupt settings were silently accepted")
	}
	next := service.Get()
	next.Language = "en"
	if _, err := service.seedProfile(next); err == nil {
		t.Fatal("update overwrote settings after load failure")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(corrupt) {
		t.Fatalf("corrupt source file was changed: %q", after)
	}
}

func TestSetAutostartRollsBackSystemStateWhenDiskCommitFails(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := New()
	systemEnabled := false
	var changes []bool
	service.autostartEnabled = func() (bool, error) { return systemEnabled, nil }
	service.setAutostart = func(enabled bool) error {
		systemEnabled = enabled
		changes = append(changes, enabled)
		if enabled {
			// Simulate a conflict appearing after the OS write but before
			// publication of settings.json.
			return os.Mkdir(service.ConfigPath(), 0o755)
		}
		return nil
	}

	if _, err := service.SetAutostart(true); err == nil {
		t.Fatal("disk commit failure was ignored")
	}
	if systemEnabled || len(changes) != 2 || !changes[0] || changes[1] {
		t.Fatalf("autostart was not compensated: enabled=%t changes=%v", systemEnabled, changes)
	}
	if service.settings.Autostart {
		t.Fatal("memory changed after compensated autostart failure")
	}
	if _, err := service.SetAutostart(true); err == nil || len(changes) != 2 {
		t.Fatal("known disk conflict must be detected before another OS write")
	}
}

func TestAutoConnectWiFiDefaultsOffAndPersists(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := New()
	if service.Get().AutoConnectWiFi {
		t.Fatal("Wi-Fi connection must be opt-in")
	}
	for _, enabled := range []bool{true, false} {
		next := service.Get()
		next.AutoConnectWiFi = enabled
		if _, err := service.seedProfile(next); err != nil {
			t.Fatal(err)
		}
		if New().Get().AutoConnectWiFi != enabled {
			t.Fatal("Wi-Fi preference did not persist")
		}
	}
}

// Seed complete historical snapshots for lifecycle and migration tests.
func (s *Store) seedProfile(next Profile) (Profile, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	if err := s.updateLocked(next); err != nil {
		return Profile{}, err
	}
	return Clone(s.settings), nil
}
