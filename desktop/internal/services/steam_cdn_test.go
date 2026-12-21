package services

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

func TestSteamCDNPreferenceDefaultsOffAndPersistsWithoutStartingCore(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	if settings.Get().SteamCDNEnabled {
		t.Fatal("must default off")
	}
	service := &EngineService{settings: settings, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
	status, err := service.SteamCDNStatus(false)
	if err != nil || status.RuntimeState != "offline" || status.Available || status.Enabled || status.Entries == nil {
		t.Fatalf("offline status must be explicit and contain an empty node list: %+v, %v", status, err)
	}
	for _, enabled := range []bool{true, false} {
		value, err := service.SetSteamCDNEnabled(enabled)
		if err != nil || value.SteamCDNEnabled != enabled {
			t.Fatal(value, err)
		}
		if config.New().Get().SteamCDNEnabled != enabled {
			t.Fatal("preference did not persist")
		}
		if service.client.Hello().ProtocolVersion != 0 {
			t.Fatal("settings must not launch privileged Core")
		}
	}
}

func TestSteamCDNFailedPersistenceKeepsPreference(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	settings := config.New()
	blockProfileWrite(t, settings)
	service := &EngineService{settings: settings, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
	if _, err := service.SetSteamCDNEnabled(true); err == nil {
		t.Fatal("expected persistence failure")
	}
	if settings.Get().SteamCDNEnabled {
		t.Fatal("failed save changed preference")
	}
}
