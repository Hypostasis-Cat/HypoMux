package services

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

func TestAdaptiveSchedulingPersistenceAndLegacySelection(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	adapters := NewAdapterService(settings)
	s := &EngineService{settings: settings, adapters: adapters, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
	if _, err := s.SaveScheduling("proxy", "adaptive-throughput", nil); err != nil {
		t.Fatal(err)
	}
	loaded := config.New().Get()
	if loaded.Strategy != "adaptive-throughput" || loaded.Weighted {
		t.Fatal("strategy not persisted", loaded.Strategy)
	}
	if _, err := s.SaveScheduling("proxy", "unknown", nil); err == nil {
		t.Fatal("accepted unknown strategy")
	}
	if config.EffectiveStrategy(settings.Get()) != "adaptive-throughput" {
		t.Fatal("invalid save changed settings")
	}
	if _, err := s.saveRuntimeSelection("proxy", false, nil); err != nil {
		t.Fatal(err)
	}
	if config.EffectiveStrategy(settings.Get()) != "round-robin" {
		t.Fatal("legacy false unexpectedly enables adaptive")
	}
}

func TestAdaptiveModePersistencePreservesStrategy(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	for _, mode := range []string{"proxy", "tun"} {
		value, err := settings.UpdateHomeStrategy(mode, false, nil, nil, "adaptive-throughput")
		if err != nil || value.Strategy != "adaptive-throughput" || value.Weighted {
			t.Fatal(value, err)
		}
	}
}
