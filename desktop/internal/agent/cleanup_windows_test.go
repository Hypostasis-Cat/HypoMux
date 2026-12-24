//go:build windows

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestAdministratorAgentChecksProxyIdentityAndClientPrivileges(t *testing.T) {
	for _, safe := range []bool{true, false} {
		t.Run(map[bool]string{true: "same_user", false: "unverified"}[safe], func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("HYPOMUX_DATA_DIR", dir)
			marker := filepath.Join(dir, "proxy-owned")
			if err := os.Mkdir(marker, 0700); err != nil {
				t.Fatal(err)
			}
			shown := 0
			a, err := New(Host{
				Privilege: services.HostPrivilegeCompatibility{Elevated: true, ProxySafe: safe},
				Show:      func() error { shown++; return nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			if a.State().Snapshot.CleanupPending != safe {
				t.Fatal("startup recovery must only inspect a verified user's marker")
			}
			if err := os.Remove(marker); err != nil {
				t.Fatal(err)
			}
			if _, err := a.Command(t.Context(), false, "proxy"); err != nil {
				t.Fatal(err)
			}
			for _, role := range []control.Role{control.Launcher, control.CLI, control.Desktop, control.MCP} {
				response := a.Handle(t.Context(), control.Peer{Role: role}, reqFor(a, "agent.quit"))
				if response.Error == nil || response.Error.Code != "forbidden" {
					t.Fatalf("unprivileged %s reached administrator controls", role)
				}
			}
			for _, method := range []string{"agent.show", "agent.ping"} {
				if out := a.Handle(t.Context(), control.Peer{Role: control.Launcher}, reqFor(a, method)); out.Error != nil {
					t.Fatal(out.Error)
				}
			}
			if shown != 1 {
				t.Fatal("second launch did not show the UI exactly once")
			}
			if out := a.Handle(t.Context(), control.Peer{Role: control.Desktop, Elevated: true}, reqFor(a, "hello")); out.Error != nil {
				t.Fatal(out.Error)
			}
		})
	}
}

// An unreadable marker exercises the actual restore path without ever
// presenting valid proxy credentials or accessing registry values.
func TestFailedStopPublishesCleanupForReattachedClientsAndTrayRetry(t *testing.T) {
	// Only a startup recovery or a guarded proxy claim owns a journal.
	dir := t.TempDir()
	marker := filepath.Join(dir, "proxy-owned")
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	a := testAgentInProfile(t, dir, func(context.Context, string) bool { return true })
	if !a.State().Snapshot.CleanupPending {
		t.Fatal("initial recovery failure not reported")
	}
	if _, err := a.Command(t.Context(), false, "proxy"); err == nil {
		t.Fatal("unreadable marker reported as restored")
	}
	checkPending := func() {
		t.Helper()
		var view observe.View
		response := ask(a, control.Desktop, reqFor(a, "state.view"))
		if response.Error != nil || json.Unmarshal(response.Result, &view) != nil || view.Snapshot.Phase != "failed" || !view.Snapshot.CleanupPending || view.Snapshot.Reason == "" {
			t.Fatalf("lost cleanup state for reattached client: %+v, %v", view.Snapshot, response.Error)
		}
		public := ask(a, control.CLI, reqFor(a, "status"))
		var projected status
		if public.Error != nil || json.Unmarshal(public.Result, &projected) != nil || !projected.CleanupPending || projected.Phase != "failed" || strings.Contains(string(public.Result), "proxy-owned") {
			t.Fatalf("public status leaked or lost the retry state: %s, %v", public.Result, public.Error)
		}
	}
	checkPending()
	stop := reqFor(a, "network.stop")
	receipt := ask(a, control.CLI, stop)
	if receipt.Error != nil {
		t.Fatal(receipt.Error)
	}
	finished := ask(a, control.CLI, reqFor(a, "operation.get", stop.ID, true))
	var op control.Operation
	if finished.Error != nil || json.Unmarshal(finished.Result, &op) != nil ||
		op.State != "failed" || op.Error == nil || op.Error.Code != "cleanup" ||
		strings.Contains(op.Error.Message, "proxy-owned") {
		t.Fatalf("missing public cleanup error: %s, %v", finished.Result, finished.Error)
	}
	if _, err := a.Command(t.Context(), true, "proxy"); err == nil {
		t.Fatal("start ignored unfinished restoration")
	}
	checkPending()
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	after, err := a.Command(t.Context(), false, "proxy")
	if err != nil || after.Phase != "stopped" || after.CleanupPending || after.CoreConnected {
		t.Fatalf("retry did not clear the marker: %+v, %v", after, err)
	}
}

func TestIdleStopDoesNotTouchUnrelatedProxyJournal(t *testing.T) {
	dir := t.TempDir()
	a := testAgentInProfile(t, dir, nil)
	marker := filepath.Join(dir, "proxy-owned")
	if err := os.WriteFile(marker, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := a.Command(t.Context(), false, "proxy")
	if err != nil || after.CleanupPending || after.Phase != "stopped" {
		t.Fatal(after, err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "{}" {
		t.Fatal("idle stop touched another journal", err)
	}
}
