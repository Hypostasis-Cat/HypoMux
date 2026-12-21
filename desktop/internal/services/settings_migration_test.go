package services

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

func TestProfileReplacementNeedsIdleSession(t *testing.T) {
	engine := &EngineService{client: engineclient.New(), lifecycleGate: make(chan struct{}, 1), runtimeBindingEnabled: true}
	defer engine.client.Close()
	for _, rollback := range []bool{false, true} {
		if _, err := engine.ReplaceLegacyProfile(rollback); err == nil {
			t.Fatal("replaced active network settings")
		}
	}
}
