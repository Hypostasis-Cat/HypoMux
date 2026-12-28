package services

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestApprovedNATBindsSelectionTargetsAndConsent(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	d := newTestDiagnostics(t, &fakeDiagnosticProbe{})
	d.settings = config.New()
	rows, _ := d.listAdapters()
	rows[0].Selected, rows[0].Allowed = true, true
	d.listAdapters = func() ([]AdapterView, error) { return rows, nil }
	d.natServers.servers = []NATServer{{ID: "custom", Address: "private.test:4567"}}
	d.natServers.selected = "custom"
	plan := ApprovedPlan{Revisions: d.settings.Revisions(), Adapters: PinAdapterConsent(rows)}
	calls := 0
	d.detectNAT = func(ctx context.Context, a AdapterView, servers []NATServer) NATDetectionResult {
		calls++
		if !slices.Equal(servers, defaultNATServers()) || a.ID != "ethernet" || ctx.Err() != nil {
			t.Fatal("external probe used wrong targets or link")
		}
		return NATDetectionResult{State: "completed", NATType: "full_cone"}
	}
	result, err := d.RunApprovedNAT(t.Context(), "ethernet", plan)
	if err != nil || result.State != "completed" || result.AdapterID != "ethernet" || result.CompletedAt.IsZero() {
		t.Fatal(result, err)
	}
	rows[0].Address = "192.0.2.20"
	if _, err := d.RunApprovedNAT(t.Context(), "ethernet", plan); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("accepted replaced source", err)
	}
	rows[0].Selected = false
	plan.Adapters = PinAdapterConsent(rows)
	if _, err := d.RunApprovedNAT(t.Context(), "ethernet", plan); err == nil {
		t.Fatal("accepted unselected card")
	}
	rows[0].Selected = true
	plan.Adapters = PinAdapterConsent(rows)
	if _, err := d.settings.UpdateFields(config.Settings{CLIRestrictions: config.CLIRestrictions{DisableCLINAT: true}}, []string{"disable_cli_nat"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RunApprovedNAT(t.Context(), "ethernet", plan); !errors.Is(err, config.ErrPlanChanged) || calls != 1 || d.NATLatest().NATType != "full_cone" {
		t.Fatal("revoked probe reached detector or overwrote prior reading", err, calls)
	}
}

func TestApprovedNATCancellationSuppressesLateReply(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	d := newTestDiagnostics(t, &fakeDiagnosticProbe{})
	d.settings = config.New()
	rows, _ := d.listAdapters()
	rows[0].Selected = true
	d.listAdapters = func() ([]AdapterView, error) { return rows, nil }
	plan := ApprovedPlan{Revisions: d.settings.Revisions(), Adapters: PinAdapterConsent(rows)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.detectNAT = func(inner context.Context, a AdapterView, targets []NATServer) NATDetectionResult {
		cancel()
		if inner.Err() == nil {
			t.Fatal("detector did not receive cancellation")
		}
		return NATDetectionResult{State: "completed", NATType: "direct", PublicEndpoint: "late"}
	}
	r, err := d.RunApprovedNAT(ctx, "ethernet", plan)
	if err != nil || r.State != "cancelled" || r.PublicEndpoint != "" || d.NATLatest().NATType != "" {
		t.Fatal(r, err)
	}
}

func TestApprovedNATRejectsLateResultAfterRebinding(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	d := newTestDiagnostics(t, &fakeDiagnosticProbe{})
	d.settings = config.New()
	rows, _ := d.listAdapters()
	rows[0].Selected = true
	d.listAdapters = func() ([]AdapterView, error) { return rows, nil }
	plan := ApprovedPlan{Revisions: d.settings.Revisions(), Adapters: PinAdapterConsent(rows)}
	d.detectNAT = func(context.Context, AdapterView, []NATServer) NATDetectionResult {
		rows[0].Address = "192.0.2.177"
		return NATDetectionResult{State: "completed", NATType: "direct"}
	}
	if _, err := d.RunApprovedNAT(t.Context(), "ethernet", plan); !errors.Is(err, config.ErrPlanChanged) || d.NATLatest().NATType != "" {
		t.Fatal("published a result for a replaced binding", err)
	}
}

func TestApprovedNetworkStopGuardsSharingAndSession(t *testing.T) {
	for _, scenario := range []string{"new_session", "new_worker", "new_client", "disabled", "restoration", "unpinned"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
			s := &EngineService{settings: config.New(), lifecycleGate: make(chan struct{}, 1), runtimeBindingEnabled: true}
			h := &hotspotSession{id: "first", status: HotspotStatus{State: "running", Clients: 2}}
			s.hotspot = h
			if scenario == "restoration" {
				s.hotspot = nil
				s.runtimeBindingRecovery = &runtimeBindingRecovery{hotspot: &HotspotConfig{}}
			}
			if scenario == "disabled" || scenario == "restoration" {
				_, err := s.settings.UpdateFields(config.Settings{CLIRestrictions: config.CLIRestrictions{DisableCLIHotspot: true}}, []string{"disable_cli_hotspot"})
				if err != nil {
					t.Fatal(err)
				}
			}
			plan := ApprovedPlan{Revisions: s.settings.Revisions()}
			if scenario != "unpinned" {
				if active, clients := plan.PinSession(s, true); !active || (s.hotspot != nil && clients != 2) {
					t.Fatal("missing stop impact")
				}
			}
			switch scenario {
			case "new_session":
				s.runtimeGeneration++
			case "new_worker":
				h.id = "replacement"
			case "new_client":
				h.status.Clients++
			}
			_, err := s.StopApproved(t.Context(), plan)
			if !errors.Is(err, config.ErrPlanChanged) || !s.runtimeBindingEnabled || h.stopRequested || s.hotspotLifecycle.Revision() != 0 {
				t.Fatal("unauthorized stop disturbed the active session", err)
			}
		})
	}
}

func TestApprovedSharingStopsOnlyReviewedWorker(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := &EngineService{lifecycleGate: make(chan struct{}, 1), settings: config.New(), runtimeBindingEnabled: true, runtimeBindingMode: "tun"}
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	h := &hotspotSession{id: "old", input: writer, stopping: make(chan struct{}), done: make(chan struct{}), status: HotspotStatus{State: "running", Clients: 2, SSID: "test"}}
	s.hotspot = h
	change, _, err := s.PrepareSharing(false)
	if err != nil {
		t.Fatal(err)
	}
	plan := ApprovedPlan{Revisions: s.settings.Revisions()}
	h.id = "replacement"
	if _, err = s.ApplySharing(t.Context(), change, plan); !errors.Is(err, config.ErrPlanChanged) || h.stopRequested {
		t.Fatal("stopped replacement", err)
	}
	fresh, _, err := s.PrepareSharing(false)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go func() {
		select {
		case <-h.stopping:
			h.mu.Lock()
			h.status = HotspotStatus{State: "stopped", CleanupComplete: true}
			h.mu.Unlock()
			close(h.done)
		case <-ctx.Done():
		}
	}()
	final, err := s.ApplySharing(ctx, fresh, plan)
	if err != nil || final.State != "stopped" || s.hotspot != nil || !s.NetworkScope().Active {
		t.Fatal(final, err)
	}
}
