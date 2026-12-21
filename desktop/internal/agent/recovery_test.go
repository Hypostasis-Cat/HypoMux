package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestDamagedProfileStartsReadOnlyAndCanBeReopened(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"mode":`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	a, err := New(Host{Quit: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if !a.RepairRequired() || a.Engine != nil || a.updater != nil || a.State().Snapshot.Phase != "repair" {
		t.Fatal("invalid profile initialized normal services")
	}
	for _, method := range []string{"network.start", "network.stop", "config.patch", "config.import", "routing.save", "update.install", "maintenance.wfp"} {
		if r := ask(a, control.Desktop, reqFor(a, method)); r.Error == nil || r.Error.Code != "forbidden" {
			t.Fatal(method, r)
		}
	}
	for _, role := range []control.Role{control.CLI, control.MCP} {
		if r := ask(a, role, reqFor(a, "hello")); r.Error == nil || strings.Contains(r.Error.Message, path) {
			t.Fatal(role, r)
		}
	}
	if _, err := a.Command(t.Context(), true, "tun"); err == nil {
		t.Fatal("native start accepted")
	}
	var reported string
	if r := ask(a, control.Desktop, reqFor(a, "config.path")); r.Error != nil || json.Unmarshal(r.Result, &reported) != nil || reported != path {
		t.Fatal(r)
	}
	if r := ask(a, control.Launcher, reqFor(a, "agent.show")); r.Error != nil {
		t.Fatal(r.Error)
	}
	select {
	case <-a.RepairRequests():
	default:
		t.Fatal("second launch did not show repair instructions")
	}
	if err := a.TryClose(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, original) {
		t.Fatal("damaged original was touched", err)
	}
	if err := os.WriteFile(path, []byte(`{"mode":"proxy","close_to_tray":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	next := testAgentInProfile(t, dir, nil)
	if next.RepairRequired() || next.Engine == nil || next.Settings.Cached().CloseToTray {
		t.Fatal("retry failed to load corrected file")
	}
}

func TestDisablingAutoConnectRevokesPendingLogin(t *testing.T) {
	a := testAgent(t, nil)
	boot, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.host.CancelBoot = func() {
		cancel()
		a.SetWaitingForNetwork(false)
	}
	a.SetWaitingForNetwork(true)
	// The final adapter scan has begun. No next poll will reread the preference.
	if r := ask(a, control.Desktop, reqFor(a, "config.autoconnect", false)); r.Error != nil {
		t.Fatal(r.Error)
	}
	if boot.Err() == nil || a.waitingNetwork.Load() {
		t.Fatal("disabling automatic acceleration left the login command armed")
	}
	if _, err := a.Command(boot, true, "proxy"); err != context.Canceled || a.operations.Current().ID != "" {
		t.Fatalf("late login was accepted: %v", err)
	}
}

func TestSteamToggleReturnsOnlyDesktopPreferences(t *testing.T) {
	a := testAgent(t, nil)
	r := ask(a, control.Desktop, reqFor(a, "steam.enable", true))
	var values map[string]json.RawMessage
	if r.Error != nil || json.Unmarshal(r.Result, &values) != nil ||
		string(values["steam_cdn_enabled"]) != "true" || values["routing_rules"] != nil || values["rule_sets"] != nil {
		t.Fatal("toggle did not return the preference-only contract", r.Error)
	}
}

func TestPendingLoginCanBeCanceledFromDesktop(t *testing.T) {
	a := testAgent(t, nil)
	a.cancel()
	a.workers.Wait()
	a.host.CancelBoot = func() { a.SetWaitingForNetwork(false) }
	a.state.Publish(observe.EngineSnapshot{Phase: "stopped"})
	before := a.State()
	a.SetWaitingForNetwork(true)
	waiting := a.State()
	if waiting.Sequence == before.Sequence || waiting.Snapshot.Phase != "waiting_network" {
		t.Fatal(waiting)
	}
	for _, role := range []control.Role{control.CLI, control.Desktop} {
		method := "status"
		if role == control.Desktop {
			method = "state.get"
		}
		var view struct {
			Phase string `json:"phase"`
		}
		if r := ask(a, role, reqFor(a, method)); r.Error != nil || json.Unmarshal(r.Result, &view) != nil || view.Phase != "waiting_network" {
			t.Fatal(role, r)
		}
	}
	a.state.Publish(observe.EngineSnapshot{Phase: "failed", CleanupPending: true})
	if a.State().Snapshot.Phase != "failed" {
		t.Fatal("pending cleanup hidden by login")
	}
	a.state.Publish(observe.EngineSnapshot{Phase: "stopped"})
	r := reqFor(a, "network.stop")
	if response := ask(a, control.Desktop, r); response.Error != nil {
		t.Fatal(response.Error)
	}
	op, err := a.operations.Get(t.Context(), control.Desktop, r.ID, true)
	if err != nil || op.Error != nil || a.State().Snapshot.Phase != "stopped" || a.waitingNetwork.Load() {
		t.Fatal(op, err, a.State())
	}
}

func TestApprovalRejectsDeviceChangesBeforeSubmitting(t *testing.T) {
	for _, method := range []string{"network.start", "scheduling.set"} {
		t.Run(method, func(t *testing.T) {
			link := services.AdapterView{ID: "first", Name: "Office", Selected: true, Operational: true, DNSServers: []string{"192.0.2.1"}}
			a := testAgent(t, func(_ context.Context, text string) bool {
				if !strings.Contains(text, "Office") {
					t.Fatal("approval did not identify the device")
				}
				link.ID = "replacement"
				return true
			})
			a.approvalInventory = func() ([]services.AdapterView, error) { return []services.AdapterView{link}, nil }
			r := reqFor(a, method)
			if method == "scheduling.set" {
				r = reqFor(a, method, "weighted", false)
			}
			out := ask(a, control.CLI, r)
			if out.Error == nil || out.Error.Code != "stale" || a.operations.Current().ID != "" {
				t.Fatal(out)
			}
		})
	}
}

func TestApprovalSupersededDuringAdapterScan(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	a := testAgent(t, func(context.Context, string) bool {
		t.Error("showed a stale approval after local stop")
		return false
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	a.approvalInventory = func() ([]services.AdapterView, error) {
		select {
		case started <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		select {
		case <-release:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	result := make(chan control.Response, 1)
	go func() { result <- ask(a, control.CLI, reqFor(a, "network.start")) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if r := ask(a, control.CLI, reqFor(a, "network.start")); r.Error == nil || r.Error.Code != "busy" {
		t.Fatal(r)
	}
	if _, err := a.Command(ctx, false, "proxy"); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case r := <-result:
		if r.Error == nil || r.Error.Code != "denied" {
			t.Fatal(r)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
