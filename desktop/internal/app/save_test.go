package app

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestRoutingServicePersistsCanonicalRules(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	adapters := services.NewAdapterService(settings)
	service := NewRouting(settings, adapters, testPublisher())
	saved, err := service.Save([]routing.Rule{
		{MatchType: "domain", Value: "*.Example.COM.", Outbound: "direct"},
		{MatchType: "process_name", Value: "steam.exe", Outbound: "aggregation"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Rules) != 2 || saved.Rules[0].MatchType != routing.MatchProcess ||
		saved.Rules[1].Value != "*.example.com" {
		t.Fatalf("unexpected saved rules: %#v", saved.Rules)
	}

	reloaded := config.New()
	reloadedService := NewRouting(reloaded, services.NewAdapterService(reloaded), testPublisher())
	snapshot, err := reloadedService.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Rules) != 2 || snapshot.Rules[0].Value != "steam.exe" {
		t.Fatalf("persistence did not round-trip: %#v", snapshot.Rules)
	}
}
