package agent

import (
	"errors"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestInstallDrainsWritesAndRemainsExclusiveUntilQuit(t *testing.T) {
	a := testAgent(t, nil)
	writing := make(chan struct{})
	release := make(chan struct{})
	a.router.register("test.write", get(func() int { close(writing); <-release; return 1 }))
	go ask(a, control.Desktop, reqFor(a, "test.write"))
	<-writing
	launched := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- a.handoff(t.Context(), func() error { close(launched); return nil })
	}()
	deadline := time.Now().Add(time.Second)
	for !a.draining.Load() {
		if time.Now().After(deadline) {
			close(release)
			t.Fatal("never entered maintenance")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-launched:
		t.Error("launched before completing write")
	default:
	}
	for _, method := range []string{"config.patch", "network.start", "routing.save", "rulesets.refresh", "update.install"} {
		if out := ask(a, control.Desktop, reqFor(a, method)); out.Error == nil || out.Error.Code != "busy" {
			t.Error("accepted during drain", method, out.Error)
		}
	}
	if _, err := a.Command(t.Context(), true, "proxy"); err == nil {
		t.Error("tray start admitted")
	}
	if out := ask(a, control.Desktop, reqFor(a, "update.progress")); out.Error != nil {
		t.Error("lost progress", out.Error)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-launched:
	default:
		t.Fatal("helper was not launched")
	}
	if !a.draining.Load() {
		t.Fatal("maintenance ended before process exit")
	}
	if out := ask(a, control.Desktop, reqFor(a, "network.start", "proxy")); out.Error == nil || out.Error.Code != "busy" {
		t.Error("accepted after handoff")
	}
}

func TestDesktopUpdateAndEditFailuresAreClassified(t *testing.T) {
	a := testAgent(t, nil)
	for _, req := range []control.Request{
		reqFor(a, "update.download", map[string]any{}),
		reqFor(a, "update.redownload", map[string]any{}),
		reqFor(a, "rulesets.save", []any{}, "superseded"),
	} {
		if out := ask(a, control.Desktop, req); out.Error == nil || out.Error.Code != "stale" {
			t.Fatal(req.Method, out.Error)
		}
	}
}

func TestFailedInstallResumesOnlyAfterCleanupAttempt(t *testing.T) {
	for _, phase := range []string{"stop", "pending", "stale", "running", "launch"} {
		t.Run(phase, func(t *testing.T) {
			a := testAgent(t, nil)
			attempts := 0
			err := a.maintain(t.Context(), func() (services.EngineSnapshot, error) {
				snap := services.EngineSnapshot{Phase: "stopped"}
				switch phase {
				case "stop":
					return snap, errors.New("stop failed")
				case "pending":
					snap.CleanupPending = true
				case "stale":
					snap.Stale = true
				case "running":
					snap.Phase = "running"
				}
				return snap, nil
			}, func() error { attempts++; return errors.New("launch failed") })
			if err == nil || a.draining.Load() || a.closing.Load() || ((phase == "launch") != (attempts == 1)) {
				t.Fatalf("phase %s: err=%v attempts=%d", phase, err, attempts)
			}
			if out := ask(a, control.Desktop, reqFor(a, "config.get")); out.Error != nil {
				t.Error("lost control", out.Error)
			}
			if _, err := a.Command(t.Context(), false, "proxy"); err != nil {
				t.Error("cannot retry stop", err)
			}
		})
	}
}

func TestUpdateInstallRejectsUnissuedCredentialWithoutCleanup(t *testing.T) {
	a := testAgent(t, nil)
	for _, role := range []control.Role{control.CLI, control.MCP, control.Launcher, control.Desktop} {
		out := ask(a, role, reqFor(a, "update.install", "untrusted.exe"))
		want := "forbidden"
		if role == control.Desktop {
			want = "stale"
		}
		if out.Error == nil || out.Error.Code != want || a.draining.Load() || a.closing.Load() {
			t.Errorf("role %s: %+v", role, out)
		}
	}
}
