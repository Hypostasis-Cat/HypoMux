package services

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

func TestApprovedEditChangesOnlyIntendedFields(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := config.New()
	if _, err := cfg.UpdateHomeStrategy("proxy", false, []string{"one", "offline"}, map[string]int{"one": 2, "offline": 8}, "round-robin"); err != nil {
		t.Fatal(err)
	}
	rows := []AdapterView{
		{ID: "one", Name: "wired", Operational: true, Address: "192.0.2.1"},
		{ID: "two", Name: "wifi", Operational: true, Address: "192.0.2.2"},
		{ID: "unapproved", Name: "private", Operational: true, Address: "192.0.2.3"},
	}
	if err := cfg.SetEgressAllowed("two", true, rows); err != nil {
		t.Fatal(err)
	}
	inventory := func() ([]AdapterView, error) { return cfg.ApplyPreferences(rows), nil }
	s := &EngineService{settings: cfg, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1), runtimeAdapters: inventory}
	defer s.client.Close()
	approve := func() ApprovedPlan {
		inv, _ := inventory()
		return ApprovedPlan{Revisions: cfg.Revisions(), Adapters: PinAdapterConsent(inv)}
	}
	start := cfg.Cached()
	edit := config.NetworkEdit{Weights: map[string]int{"one": 5}}
	plan := approve()
	rows[0].Address = "192.0.2.9"
	if err := s.ApplyNetwork(t.Context(), edit, plan, s.NetworkScope()); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("accepted replaced address", err)
	}
	if err := s.ApplyNetwork(t.Context(), edit, approve(), s.NetworkScope()); err != nil {
		t.Fatal(err)
	}
	got := config.New().Cached()
	if !slices.Equal(got.SelectedAdapterIDs, start.SelectedAdapterIDs) || got.Strategy != "round-robin" || got.AdapterWeights["one"] != 5 || got.AdapterWeights["offline"] != 8 {
		t.Fatal(got.SelectedAdapterIDs, got.AdapterWeights)
	}
	edit = config.NetworkEdit{Mode: "tun", Strategy: "weighted", Selected: []string{"two", "one"}, Weights: map[string]int{"two": 7}}
	if err := s.ApplyNetwork(t.Context(), edit, approve(), s.NetworkScope()); err != nil {
		t.Fatal(err)
	}
	got = config.New().Cached()
	if !slices.Equal(start.AllowedAdapterIDs, got.AllowedAdapterIDs) || !slices.Equal(got.SelectedAdapterIDs, edit.Selected) || got.Mode != "tun" || !got.Weighted || got.AdapterWeights["two"] != 7 || got.AdapterWeights["one"] != 5 || got.AdapterWeights["offline"] != 8 {
		t.Fatal("profile or grants changed unexpectedly")
	}
	before := cfg.Revisions()
	for _, e := range []config.NetworkEdit{
		{Selected: []string{}}, {Selected: []string{"unapproved"}}, {Selected: []string{"one", "one"}},
		{Weights: map[string]int{"one": 101}}, {Weights: map[string]int{"offline": 9}}, {Selected: []string{"one"}, Weights: map[string]int{"two": 8}},
	} {
		if err := s.ApplyNetwork(t.Context(), e, approve(), s.NetworkScope()); err == nil || cfg.Revisions() != before {
			t.Fatal("accepted invalid edit", e, err)
		}
	}
	stale := s.NetworkScope()
	s.runtimeGeneration++
	if err := s.ApplyNetwork(t.Context(), edit, approve(), stale); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("accepted changed lifecycle", err)
	}
}

func TestApprovedLiveEditPreservesOrderAndRejectsSwitch(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := config.New()
	p, err := cfg.UpdateHomeStrategy("proxy", true, []string{"a", "b"}, map[string]int{"a": 2, "b": 3}, "weighted")
	if err != nil {
		t.Fatal(err)
	}
	rows := cfg.ApplyPreferences([]AdapterView{
		{ID: "a", Name: "first", Operational: true, Address: "192.0.2.1"},
		{ID: "b", Name: "second", Operational: true, Address: "192.0.2.2"},
	})
	scope := NetworkScope{Active: true, Mode: "proxy", Members: []AdapterView{rows[1], rows[0]}, bindings: rows}
	_, pool, err := scope.Resolve(p, config.NetworkEdit{Weights: map[string]int{"a": 7}}, rows)
	if err != nil || len(pool) != 2 || pool[0].ID != "b" || pool[1].Weight != 7 || scope.Members[1].Weight != 2 {
		t.Fatal(pool, err)
	}
	if _, _, err := scope.Resolve(p, config.NetworkEdit{Mode: "tun"}, rows); !errors.Is(err, ErrStopBeforeEdit) {
		t.Fatal("switched live mode", err)
	}
	rows[1].Address = rows[0].Address
	if _, _, err := scope.Resolve(p, config.NetworkEdit{Selected: []string{"a", "b"}}, rows); !errors.Is(err, config.ErrInvalidNetworkEdit) {
		t.Fatal("accepted duplicate source", err)
	}
}

func TestRevokedApprovedEditCompensatesCore(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := config.New()
	if _, err := cfg.UpdateHomeStrategy("proxy", false, []string{"a"}, map[string]int{"a": 1}, "round-robin"); err != nil {
		t.Fatal(err)
	}
	rev := cfg.Revisions()
	edit := config.NetworkEdit{Strategy: "weighted", Weights: map[string]int{"a": 6}}
	previous := json.RawMessage(`{"strategy":"round-robin","adapters":[{"name":"old","weight":1}]}`)
	calls := 0
	err := commitScheduling(t.Context(), func(ctx context.Context, method string, value, dst any) error {
		calls++
		if calls == 1 {
			*dst.(*json.RawMessage) = previous
			_, err := cfg.UpdateFields(config.Settings{DisableExternalControl: true}, []string{"disable_external_control"})
			return err
		}
		if ctx.Err() != nil || !reflect.DeepEqual(previous, value) {
			t.Fatal("rollback lost prior bindings")
		}
		return nil
	}, edit, func() error { return cfg.CommitApprovedNetwork(rev, edit) })
	if !errors.Is(err, config.ErrPlanChanged) || calls != 2 || cfg.Cached().AdapterWeights["a"] != 1 || !cfg.Cached().DisableExternalControl {
		t.Fatal("revocation was not atomic", calls, err)
	}
}
