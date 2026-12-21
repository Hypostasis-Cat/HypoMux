package app

import (
	"encoding/json"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestPreviewRoutingBatchClassifiesNormalizedValues(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	service := NewRouting(settings, services.NewAdapterService(settings), testPublisher())
	preview, err := service.PreviewBatch(
		routing.MatchDomain,
		[]string{"New.Example.", "new.example", "same.example", "move.example", "https://invalid/path"},
		"direct",
		[]routing.Rule{
			{MatchType: routing.MatchDomain, Value: "same.example", Outbound: "direct"},
			{MatchType: routing.MatchDomain, Value: "move.example", Outbound: "aggregation", Disabled: true, Priority: 70},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if preview.AddCount != 1 || preview.DuplicateCount != 2 || preview.ConflictCount != 1 || preview.InvalidCount != 1 {
		t.Fatalf("unexpected batch counts: %#v", preview)
	}
	statuses := []string{
		routing.RoutingBatchAdd,
		routing.RoutingBatchDuplicate,
		routing.RoutingBatchDuplicate,
		routing.RoutingBatchConflict,
		routing.RoutingBatchInvalid,
	}
	for index, status := range statuses {
		if preview.Items[index].Status != status {
			t.Fatalf("item %d status = %q, want %q", index, preview.Items[index].Status, status)
		}
	}
	if preview.Items[0].Rule.Value != "new.example" || preview.Items[3].ExistingOutbound != "aggregation" {
		t.Fatalf("batch values were not normalized: %#v", preview.Items)
	}
	if replacement := preview.Items[3].Rule; !replacement.Disabled || replacement.Priority != 70 || replacement.Outbound != "direct" {
		t.Fatalf("replacement lost the existing state: %#v", replacement)
	}
	if preview.Items[0].Rule.Disabled {
		t.Fatal("new rules should remain enabled")
	}
}

func TestPreviewRoutingBatchRejectsOversizedInput(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	service := NewRouting(settings, services.NewAdapterService(settings), testPublisher())
	values := make([]string, routing.RoutingBatchMaxValues+1)
	if _, err := service.PreviewBatch(routing.MatchIP, values, "direct", nil); err == nil {
		t.Fatal("expected oversized batch to be rejected")
	}
}

func TestRoutingPreferencesRoundTripAndDisabledOutbound(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	service := NewRouting(settings, services.NewAdapterService(settings), testPublisher())
	rules, err := routing.ParseJSON([]byte(`[{"match_type":"process","value":"old.exe","outbound":"nic_missing","disabled":true,"priority":80},{"match_type":"ip","value":"192.0.2.1","outbound":"direct","priority":90}]`))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := service.Save(rules)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Rules[0].MatchType != routing.MatchIP || !saved.Rules[1].Disabled {
		t.Fatalf("lost preferences: %#v", saved.Rules)
	}
	reloaded := config.New().Get().RoutingRules
	if len(reloaded) != 2 || reloaded[1].Priority != 80 || !reloaded[1].Disabled {
		t.Fatalf("lost preferences after restart: %#v", reloaded)
	}
	reloaded[1].Disabled = false
	if _, err := service.Save(reloaded); err == nil {
		t.Fatal("enabled unavailable rule must fail")
	}
	if !settings.Get().RoutingRules[1].Disabled {
		t.Fatal("failed save modified persisted rules")
	}
	data, _ := json.Marshal(saved.Rules)
	imported, err := routing.ParseBackup(data)
	if err != nil || len(imported.Rules) != 2 || !imported.Rules[1].Disabled || imported.Rules[0].Priority != 90 {
		t.Fatalf("backup lost preferences: %s: %v", data, err)
	}
}

func TestSaveRoutingOrderPersistsWithEmptyListAndAppliesToNewRules(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	service := NewRouting(settings, services.NewAdapterService(settings), testPublisher())
	order := []string{routing.MatchIP, routing.MatchDomain, routing.MatchProcess}
	if _, err := service.SaveOrdered(nil, order); err != nil {
		t.Fatal(err)
	}
	reloaded := config.New()
	if got := routing.MatchOrder(reloaded.Cached().RoutingRules, reloaded.Cached().RoutingMatchOrder); got[0] != routing.MatchIP || got[2] != routing.MatchProcess {
		t.Fatal(got)
	}
	saved, err := service.Save([]routing.Rule{{MatchType: routing.MatchProcess, Value: "app.exe", Outbound: "direct", Priority: 999}, {MatchType: routing.MatchIP, Value: "203.0.113.0/24", Outbound: "aggregation"}})
	if err != nil || saved.Rules[0].MatchType != routing.MatchIP || saved.Rules[1].Priority != 0 {
		t.Fatalf("new rules ignore order: %#v %v", saved, err)
	}
	if _, err := service.SaveOrdered(nil, []string{routing.MatchIP, routing.MatchIP, routing.MatchDomain}); err == nil {
		t.Fatal("accepted duplicate types")
	}
	snapshot, err := service.Snapshot()
	if err != nil || len(snapshot.Rules) != 2 {
		t.Fatal("failed save changed rules")
	}
}

func TestRoutingStaleClientSaveRejected(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	routes := NewRouting(settings, services.NewAdapterService(settings), testPublisher())
	state := settings.Routing()
	old := routingRevision(state)
	state.Rules = []routing.Rule{{MatchType: "process", Value: "cs2.exe", Outbound: "direct"}}
	if err := settings.CommitRouting(&state); err != nil {
		t.Fatal(err)
	}
	if _, err := routes.SaveOrderedChecked(nil, []string{"process", "domain", "ip"}, old); err == nil {
		t.Fatal("stale draft overwrote new rule")
	}
	if len(settings.Get().RoutingRules) != 1 {
		t.Fatal("rule lost")
	}
}
