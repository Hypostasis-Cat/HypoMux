//go:build windows

package services

import (
	"errors"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestApprovedSharingPinsSavedPreferencesAndActiveTUN(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := &EngineService{settings: config.New(), lifecycleGate: make(chan struct{}, 1), runtimeBindingEnabled: true, runtimeBindingMode: "tun"}
	s.runtimeAdapters = func() ([]AdapterView, error) { return nil, nil }
	s.activeTUN.endpoint = "fixture"
	if _, _, err := s.PrepareSharing(true); !errors.Is(err, ErrHotspotPreferences) {
		t.Fatal(err)
	}
	pref := HotspotConfig{SSID: "fixture", Password: "fake-password-123", Band: "auto"}
	if err := s.SaveHotspotPreferences(pref); err != nil {
		t.Fatal(err)
	}
	p := ApprovedPlan{Revisions: s.settings.Revisions()}
	change, snapshot, err := s.PrepareSharing(true)
	if err != nil || !strings.Contains(change.Prompt(snapshot), pref.SSID) || strings.Contains(change.Prompt(snapshot), pref.Password) {
		t.Fatal("invalid preview", err)
	}
	if err := s.checkSharing(t.Context(), change, p); err != nil {
		t.Fatal(err)
	}
	s.runtimeGeneration++
	if err := s.checkSharing(t.Context(), change, p); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("accepted replacement TUN", err)
	}
	change, _, err = s.PrepareSharing(true)
	if err != nil {
		t.Fatal(err)
	}
	pref.Password = "other-fake-password"
	if err := s.SaveHotspotPreferences(pref); err != nil {
		t.Fatal(err)
	}
	if err := s.checkSharing(t.Context(), change, p); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("accepted changed preferences", err)
	}
	change, _, err = s.PrepareSharing(true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.settings.UpdateFields(config.Settings{CLIRestrictions: config.CLIRestrictions{DisableCLIHotspot: true}}, []string{"disable_cli_hotspot"}); err != nil {
		t.Fatal(err)
	}
	if err := s.checkSharing(t.Context(), change, p); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("accepted revoked authorization", err)
	}
}
