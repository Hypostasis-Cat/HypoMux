package services

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

func TestLatencySchedulingPersistence(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	s := &EngineService{settings: settings, adapters: NewAdapterService(settings), client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
	for _, mode := range []string{"proxy", "tun"} {
		if _, err := s.SaveScheduling(mode, "latency-first", nil); err != nil {
			t.Fatal(err)
		}
		loaded := config.New().Get()
		if loaded.Strategy != "latency-first" || loaded.Weighted || loaded.Mode != mode {
			t.Fatal(loaded)
		}
	}
}
