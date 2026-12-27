package agent

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

func TestMultipathDesktopOnly(t *testing.T) {
	a := testAgent(t, nil)
	for _, method := range []string{"multipath.start", "multipath.stop", "multipath.status", "gateway.setup"} {
		r := reqFor(a, method)
		for _, role := range []control.Role{"", control.CLI, control.MCP, control.Launcher} {
			if out := ask(a, role, r); out.Error == nil || out.Error.Code != "forbidden" {
				t.Fatalf("%s allowed %s", method, role)
			}
		}
		if out := a.Handle(t.Context(), control.Peer{Role: control.Desktop}, r); out.Error == nil || out.Error.Code != "forbidden" {
			t.Fatal("missing peer identity", method)
		}
		a.host.Privilege.Elevated = true
		if out := ask(a, control.Desktop, r); out.Error == nil || out.Error.Code != "forbidden" {
			t.Fatal("unelevated caller reached elevated session", method)
		}
		a.host.Privilege.Elevated = false
		r.AgentID = ""
		if out := ask(a, control.Desktop, r); out.Error == nil || out.Error.Code != "stale" {
			t.Fatal("unbound client accepted", method)
		}
	}
}

func TestMultipathStrictRequest(t *testing.T) {
	for _, invalid := range []string{
		`{"mode":"independent","scheduler":"eta","plan_path":"other.json"}`,
		`{"mode":"independent","mode":"paired","scheduler":"eta"}`,
		`{"mode":"shared","Scheduler":"adaptive"}`,
		`{"mode":"shared","scheduler":"eta","exit_id":""}`,
		`{"mode":"shared","scheduler":"eta","target":null}`,
		`{"mode":"paired","scheduler":"balanced","exit_id":"../remote_a"}`,
		`{"mode":"paired","scheduler":"eta","exit_id":"remote_"}`,
		`{"mode":"proxy","scheduler":"eta","exit_id":"remote_b","target":"localhost:443"}`,
		`{"mode":"proxy","scheduler":"eta","exit_id":"remote_b","target":"192.168.0.2:443"}`,
		`{"mode":"proxy","scheduler":"eta","exit_id":"remote_b","target":"1.1.1.1:22"}`,
		`{"mode":"proxy","scheduler":"eta","exit_id":"remote_b","target":"public"}`,
		`{"mode":"route","scheduler":"eta","exit_id":"remote_b","target":"public"}`,
	} {
		if _, ok := parseMultipath([]byte(invalid)); ok {
			t.Error("accepted invalid request", invalid)
		}
	}
}

func readMultipath(t *testing.T, a *Agent, r control.Request) multipathStatus {
	t.Helper()
	reply := ask(a, control.Desktop, r)
	var s multipathStatus
	if reply.Error != nil || json.Unmarshal(reply.Result, &s) != nil {
		t.Fatalf("%s returned an invalid status: %v", r.Method, reply.Error)
	}
	return s
}

func TestMultipathStopForgetAndDrain(t *testing.T) {
	a := testAgent(t, nil)
	started := make(chan engineclient.MultipathRequest, 1)
	finished := make(chan struct{}, 1)
	const password = "fixture-password-only"
	a.multipath.run = func(ctx context.Context, r engineclient.MultipathRequest, listening func(*engineclient.MultipathProxy)) engineclient.MultipathReply {
		if r.Mode == "proxy" {
			listening(&engineclient.MultipathProxy{Address: "127.0.0.1:30000", User: "demo", Password: password})
		}
		started <- r
		<-ctx.Done()
		finished <- struct{}{}
		return engineclient.MultipathReply{State: "error", Error: "failed"}
	}
	start := reqFor(a, "multipath.start", map[string]string{
		"mode": "proxy", "scheduler": "eta", "exit_id": "remote_a", "target": "1.1.1.1:443",
	})
	if s := readMultipath(t, a, start); s.State != "running" || s.Proxy != nil {
		t.Fatal("no immediate acknowledgment")
	}
	plan := filepath.Join(filepath.Dir(a.Settings.ConfigPath()), "multipath", "plan.json")
	if req := <-started; req.PlanPath != plan {
		t.Fatal("wrong private plan path")
	}
	if s := readMultipath(t, a, start); s.Error != "busy" || s.Proxy != nil {
		t.Fatal("concurrent start accepted or leaked credentials")
	}
	status := reqFor(a, "multipath.status")
	s := readMultipath(t, a, status)
	if s.State != "listening" || s.Proxy == nil || s.Proxy.Password != password || s.PlanPath != plan ||
		s.ExpiresAt == nil || time.Until(*s.ExpiresAt) <= 0 || time.Until(*s.ExpiresAt) > 10*time.Minute {
		t.Fatal("missing live listener details")
	}
	for _, method := range []string{"state.view", "operation.current", "diagnostics.logs"} {
		out := ask(a, control.Desktop, reqFor(a, method))
		if out.Error != nil || strings.Contains(string(out.Result), password) {
			t.Fatal("credential leaked outside the live status", method)
		}
	}
	for _, r := range []control.Request{reqFor(a, "multipath.stop"), status} {
		if s := readMultipath(t, a, r); s.State != "idle" || s.Proxy != nil || s.ExpiresAt != nil || s.Target != "" {
			t.Fatal("stale listener information")
		}
	}
	select {
	case <-finished:
	default:
		t.Fatal("stop returned before process exit")
	}
	if out := ask(a, control.Desktop, start); out.Error == nil || out.Error.Code != "stale" || len(out.Result) != 0 {
		t.Fatal("replay restored credentials or relaunched a job")
	}
	demo := reqFor(a, "multipath.start", map[string]string{"mode": "shared", "scheduler": "adaptive"})
	if s := readMultipath(t, a, demo); s.State != "running" || (<-started).PlanPath != "" {
		t.Fatal("local demo unexpectedly opened the pairing plan")
	}
	failure := errors.New("injected exit failure")
	err := a.shutdown(true, func() error {
		select {
		case <-finished:
		default:
			t.Error("maintenance did not wait for child cleanup")
		}
		return failure
	})
	if !errors.Is(err, failure) || readMultipath(t, a, status).State != "idle" {
		t.Fatal("failed maintenance revived a task")
	}
}

func TestMultipathExpiry(t *testing.T) {
	for _, mode := range []string{"independent", "proxy"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
				defer cancel()
				m := multipathTool{cancel: cancel, done: make(chan struct{})}
				m.run = func(ctx context.Context, req engineclient.MultipathRequest, listening func(*engineclient.MultipathProxy)) engineclient.MultipathReply {
					if req.Mode == "proxy" {
						listening(&engineclient.MultipathProxy{Password: "fixture-only"})
					}
					<-ctx.Done()
					if m.snapshot("plan").Proxy != nil {
						t.Fatal("credentials readable during expiry cleanup")
					}
					return engineclient.MultipathReply{State: "error", Error: "failed"}
				}
				m.execute(ctx, engineclient.MultipathRequest{Mode: mode})
				s := m.snapshot("plan")
				if s.Proxy != nil || s.ExpiresAt != nil || m.done != nil ||
					(mode == "proxy" && s.State != "idle") || (mode != "proxy" && s.Error != "timeout") {
					t.Fatal("invalid expiration state", s.State, s.Error)
				}
			})
		})
	}
}
