package services

import (
	"slices"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestPoolEditKeepsDisconnectedIntentAndDedicatedEgress(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := config.New()
	if _, err := cfg.UpdateHome("proxy", true, []string{"a", "offline"}, map[string]int{"a": 5, "offline": 3}); err != nil {
		t.Fatal(err)
	}
	if err := NewAdapterService(cfg).persistSelection("proxy", false, []AdapterView{{ID: "a", Weight: 5}, {ID: "b", Weight: 6, Selected: true}}); err != nil {
		t.Fatal(err)
	}
	x := config.New().Cached()
	if !slices.Equal(x.SelectedAdapterIDs, []string{"b", "offline"}) || x.AdapterWeights["offline"] != 3 || !slices.Contains(x.AllowedAdapterIDs, "a") || !slices.Contains(x.AllowedAdapterIDs, "b") {
		t.Fatalf("lost intent: %+v", x)
	}
}
