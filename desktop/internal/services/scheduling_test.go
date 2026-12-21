package services

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func TestStrategyOnlyApprovalDoesNotRewriteInventory(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := config.New()
	ids := []string{"offline", "second", "first"}
	weights := map[string]int{"offline": 8, "second": 2}
	if _, err := cfg.UpdateHomeStrategy("proxy", false, ids, weights, "round-robin"); err != nil {
		t.Fatal(err)
	}
	inventory := cfg.ApplyPreferences([]AdapterView{
		{ID: "first", Operational: true}, {ID: "second", Operational: true}, {ID: "unrelated", Operational: true},
	})
	s := &EngineService{settings: cfg, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1),
		runtimeAdapters: func() ([]AdapterView, error) { return inventory, nil }}
	defer s.client.Close()
	pinned := ApprovedPlan{Revisions: cfg.Revisions(), Adapters: PinAdapterConsent(inventory)}
	if err := s.ApplyStrategy(t.Context(), "weighted", pinned); err != nil {
		t.Fatal(err)
	}
	got := config.New().Cached()
	if got.Strategy != "weighted" || !got.Weighted || !reflect.DeepEqual(got.SelectedAdapterIDs, ids) ||
		!reflect.DeepEqual(got.AdapterWeights, weights) {
		t.Fatalf("strategy edit changed link intent: %v %v", got.SelectedAdapterIDs, got.AdapterWeights)
	}
}

func TestSchedulingCancellationAfterApplyCompensates(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	previous := json.RawMessage(`{"strategy":"round-robin"}`)
	err := commitScheduling(ctx, func(step context.Context, _ string, data, dst any) error {
		calls++
		if calls == 1 {
			*dst.(*json.RawMessage) = previous
			cancel()
			return nil
		}
		if step.Err() != nil || !reflect.DeepEqual(data, previous) {
			t.Fatal("rollback did not retain an independent budget and previous state")
		}
		return nil
	}, "weighted", func() error { t.Error("saved a canceled request"); return nil })
	if !errors.Is(err, context.Canceled) || calls != 2 {
		t.Fatalf("canceled apply was not compensated: calls=%d err=%v", calls, err)
	}
}

func TestSchedulingCommitRollsBackOnlyFailedPersistence(t *testing.T) {
	for _, stage := range []string{"success", "apply", "persist", "rollback"} {
		t.Run(stage, func(t *testing.T) {
			previous := json.RawMessage(`{"strategy":"adaptive-throughput","weighted":false,"adapters":[{"name":"original"}]}`)
			calls, saves := 0, 0
			request := func(ctx context.Context, method string, params any, result any) error {
				calls++
				if method != "engine.scheduling" {
					t.Fatal(method)
				}
				if calls == 1 {
					if stage == "apply" {
						return errors.New("apply failed")
					}
					*result.(*json.RawMessage) = previous
				} else {
					if string(params.(json.RawMessage)) != string(previous) {
						t.Fatal("rollback lost original bindings")
					}
					if stage == "rollback" {
						return errors.New("rollback failed")
					}
				}
				return nil
			}
			err := commitScheduling(context.Background(), request, map[string]any{"weighted": true}, func() error {
				saves++
				if stage == "persist" || stage == "rollback" {
					return errors.New("disk full")
				}
				return nil
			})
			if (err == nil) != (stage == "success") {
				t.Fatal(stage, err)
			}
			if stage == "apply" && saves != 0 {
				t.Fatal("persisted rejected update")
			}
			if (stage == "persist" || stage == "rollback") && calls != 2 {
				t.Fatal("missing rollback")
			}
			if stage == "success" && calls != 1 {
				t.Fatal("rolled back successful update")
			}
		})
	}
}

func TestDiagnosticSelectionPreservesModeStrategyWeightsAndRules(t *testing.T) {
	for _, strategy := range []string{"round-robin", "weighted", "adaptive-throughput", "latency-first"} {
		t.Run(strategy, func(t *testing.T) {
			t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
			settings := config.New()
			next := settings.Get()
			next.Mode = "proxy"
			next.Strategy = strategy
			next.Weighted = strategy == "weighted"
			next.SelectedAdapterIDs = []string{"previous"}
			next.AdapterWeights = map[string]int{"previous": 9}
			next.RoutingRules = []routing.Rule{{MatchType: "process", Value: "cs2.exe", Outbound: "direct"}}
			if _, err := settings.UpdateHomeStrategy(next.Mode, next.Weighted, next.SelectedAdapterIDs, next.AdapterWeights, next.Strategy); err != nil {
				t.Fatal(err)
			}
			state := settings.Routing()
			state.Rules = next.RoutingRules
			if err := settings.CommitRouting(&state); err != nil {
				t.Fatal(err)
			}
			s := &EngineService{settings: settings, adapters: NewAdapterService(settings), client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
			// This removes a visible selection. Missing devices retain their
			// intent until an explicit removal, regardless of the host running this test.
			s.runtimeAdapters = func() ([]AdapterView, error) {
				return []AdapterView{{ID: "previous", Operational: true, Selected: true}}, nil
			}
			if _, err := s.SaveDiagnosticSelection(nil); err != nil {
				t.Fatal(err)
			}
			next.SelectedAdapterIDs = nil
			if got := settings.Get(); len(got.SelectedAdapterIDs) != 0 || got.Mode != next.Mode || got.Strategy != strategy || got.Weighted != next.Weighted || !reflect.DeepEqual(got.AdapterWeights, next.AdapterWeights) || !reflect.DeepEqual(got.RoutingRules, next.RoutingRules) {
				t.Fatalf("selection changed unrelated configuration: %+v", got)
			}
			if _, err := s.SaveDiagnosticSelection([]string{"not-a-real-adapter-for-test"}); err == nil {
				t.Fatal("accepted missing adapter")
			}
			if len(settings.Get().SelectedAdapterIDs) != 0 || s.client.Hello().ProtocolVersion != 0 {
				t.Fatal("rejected selection changed configuration or launched Core")
			}
		})
	}
}

func TestSchedulingAdaptersUsesCurrentOSBinding(t *testing.T) {
	available := []AdapterView{{ID: "a", Name: "a", Address: "192.0.2.1", IfIndex: 3, Operational: true, Weight: 1}}
	requested := []AdapterView{{ID: "a", Name: "spoofed", Address: "203.0.113.1", IfIndex: 99, Weight: 7, Selected: true}}
	selected, err := schedulingAdapters(requested, available)
	if err != nil {
		t.Fatal(err)
	}
	if selected[0].Name != "a" || selected[0].IfIndex != 3 || selected[0].Address != "192.0.2.1" || selected[0].Weight != 7 {
		t.Fatal(selected)
	}
	for _, bad := range [][]AdapterView{nil, {{ID: "missing", Selected: true}}, {requested[0], requested[0]}} {
		if _, err := schedulingAdapters(bad, available); err == nil {
			t.Fatal("accepted invalid pool", bad)
		}
	}
}

func TestSchedulingStoppedPersistenceAndFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	settings := config.New()
	adapters := NewAdapterService(settings)
	s := &EngineService{settings: settings, adapters: adapters, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
	adapters.saveRuntimeSelection = s.saveRuntimeSelection
	if _, err := adapters.SaveSelection("proxy", true, nil); err != nil {
		t.Fatal(err)
	}
	if !config.New().Get().Weighted {
		t.Fatal("save did not persist")
	}
	blockProfileWrite(t, settings)
	if _, err := adapters.SaveSelection("proxy", false, nil); err == nil {
		t.Fatal("expected persistence error")
	}
	if !settings.Get().Weighted {
		t.Fatal("failed save changed preferences")
	}
	if s.client.Hello().ProtocolVersion != 0 {
		t.Fatal("settings started Core")
	}
}

func TestAdapterEditsReturnTheValidatedInventory(t *testing.T) {
	for _, operation := range []string{"schedule", "diagnostics", "egress"} {
		t.Run(operation, func(t *testing.T) {
			t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
			cfg := config.New()
			s := &EngineService{settings: cfg, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
			scans := 0
			inventory := []AdapterView{{ID: "a", Name: "OS name", Weight: 1, Operational: true}}
			s.runtimeAdapters = func() ([]AdapterView, error) {
				scans++
				if scans > 1 {
					return nil, errors.New("device unplugged after commit")
				}
				return inventory, nil
			}
			var got []AdapterView
			var err error
			switch operation {
			case "schedule":
				got, err = s.SaveScheduling("proxy", "weighted", []AdapterView{{ID: "a", Name: "old name", Selected: true, Weight: 7}})
			case "diagnostics":
				got, err = s.SaveDiagnosticSelection([]string{"a"})
			case "egress":
				got, err = s.SetEgressAllowed("a", true)
			}
			if err != nil || scans != 1 || len(got) != 1 || got[0].Name != "OS name" || !got[0].Allowed || got[0].Selected != (operation != "egress") {
				t.Fatalf("unexpected response after %d scans: %+v %v", scans, got, err)
			}
			if operation == "schedule" && got[0].Weight != 7 {
				t.Fatalf("lost weight: %+v", got)
			}
			if inventory[0].Selected || inventory[0].Allowed || !reflect.DeepEqual(got, config.New().ApplyPreferences(inventory)) {
				t.Fatal("response differs from persisted preferences or mutated inventory")
			}
		})
	}
}

func TestRejectInterruptedOrInvalidScheduling(t *testing.T) {
	for _, cause := range []string{"cancel", "exit", "lost core", "duplicate unchecked", "blank id", "invalid weight"} {
		t.Run(cause, func(t *testing.T) {
			t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
			cfg := config.New()
			before := cfg.Cached()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := &EngineService{settings: cfg, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
			edits := []AdapterView{{ID: "a", Selected: true, Weight: 1}}
			s.runtimeAdapters = func() ([]AdapterView, error) {
				switch cause {
				case "cancel":
					cancel()
				case "exit":
					s.closing = true
				case "lost core":
					s.runtimeBindingEnabled = true
				}
				return []AdapterView{{ID: "a", Weight: 1, Operational: true}}, nil
			}
			switch cause {
			case "duplicate unchecked":
				edits = append(edits, AdapterView{ID: "a", Weight: 2})
			case "blank id":
				edits = append(edits, AdapterView{ID: " ", Weight: 2})
			case "invalid weight":
				edits = append(edits, AdapterView{ID: "b", Weight: config.AdapterWeightMax + 1})
			}
			_, err := s.saveScheduling(ctx, "proxy", "weighted", edits, nil)
			if err == nil || !reflect.DeepEqual(before, cfg.Cached()) || len(s.lifecycleGate) != 0 {
				t.Fatalf("invalid edit changed settings or retained lifecycle gate: %v", err)
			}
		})
	}
}
