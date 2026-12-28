package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestApprovedDiagnosticPinsSelectionAndCancels(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	started := make(chan struct{})
	s := newTestDiagnostics(t, &fakeDiagnosticProbe{started: started, block: true})
	s.settings = config.New()
	rows, _ := s.listAdapters()
	rows[0].Selected = true
	s.listAdapters = func() ([]AdapterView, error) { return rows, nil }
	plan := ApprovedPlan{Revisions: s.settings.Revisions(), Adapters: PinAdapterConsent(rows)}
	ids := []string{rows[0].ID}
	rows[0].Address = "192.0.2.23"
	if _, err := s.RunApproved(t.Context(), ids, plan); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("consent reused on new address", err)
	}
	plan.Adapters = PinAdapterConsent(rows)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan DiagnosticSnapshot, 1)
	go func() { result, _ := s.RunApproved(ctx, ids, plan); done <- result }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("probe did not start")
	}
	if _, err := s.Run(ids); !errors.Is(err, ErrDiagnosticsBusy) {
		t.Fatal("desktop displaced probe", err)
	}
	cancel()
	select {
	case result := <-done:
		if result.State != "cancelled" {
			t.Fatal(result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("probe survived cancellation")
	}
}

func TestTUNConnectivityStatesAreIndependentOfNotice(t *testing.T) {
	var state tunRuntime
	if state.connectivityState() != "unknown" {
		t.Fatal("invented probe")
	}
	state.setConnectivityOutcome(errors.New("failed"))
	state.notice = "different localized notice"
	if state.connectivityState() != "unverified" {
		t.Fatal(state)
	}
	state.setConnectivityOutcome(nil)
	if state.connectivityState() != "verified" {
		t.Fatal(state)
	}
	state.bypass = true
	if state.connectivityState() != "skipped" {
		t.Fatal(state)
	}
}

func TestApprovedDiagnosticHonorsRevocation(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := newTestDiagnostics(t, &fakeDiagnosticProbe{})
	s.settings = config.New()
	rows, _ := s.listAdapters()
	rows[0].Selected = true
	s.listAdapters = func() ([]AdapterView, error) { return rows, nil }
	plan := ApprovedPlan{Revisions: s.settings.Revisions(), Adapters: PinAdapterConsent(rows)}
	if _, err := s.settings.UpdateFields(config.Settings{DisableExternalControl: true}, []string{"disable_external_control"}); err != nil {
		t.Fatal(err)
	}
	for _, rev := range []config.Revisions{plan.Revisions, s.settings.Revisions()} {
		plan.Revisions = rev
		result, err := s.RunApproved(t.Context(), []string{rows[0].ID}, plan)
		if !errors.Is(err, config.ErrPlanChanged) || result.Completed != 0 || result.State != "cancelled" {
			t.Fatal("probe allowed after revocation", result, err)
		}
	}
}
