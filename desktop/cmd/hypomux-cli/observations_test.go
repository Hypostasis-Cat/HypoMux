package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/releaseversion"
)

func invokeJSON(t *testing.T, b backend, cmd string, want int) string {
	t.Helper()
	var w, e bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	code := runWithBackend(ctx, strings.Fields(cmd+" --json"), &w, &e, b)
	if code != want || !json.Valid(w.Bytes()) || e.Len() > 0 || !strings.Contains(w.String(), `"schemaVersion":1`) {
		t.Fatalf("%s => %d %s %s", cmd, code, w.String(), e.String())
	}
	return w.String()
}

func TestObservationOptions(t *testing.T) {
	for _, bad := range []string{
		"doctor --count 2", "--per-adapter", "status --latest", "status --adapter a", "diagnose --wait", "preflight --dry-run",
		"diagnose --latest --adapter link-a", "diagnose --adapter link-a --adapter link-a", "traffic watch --count=0", "traffic watch --count=bad",
		"traffic watch --per-adapter=true", "proxy show --wait", "--version status", "--version --version", "--latest",
	} {
		if _, err := parse(strings.Fields(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, cmd := range []string{"version", "--version", "doctor", "diagnose", "diagnose --adapter link-1 --adapter link-2", "diagnose --latest", "proxy show", "traffic watch --per-adapter --count 1", "preflight", "report"} {
		if _, err := parse(strings.Fields(cmd)); err != nil {
			t.Errorf("%s: %v", cmd, err)
		}
	}
	if strings.Contains(usage("status"), "--wait") || !strings.Contains(usage("traffic"), "--count") || !strings.Contains(usage("diagnose"), "--latest") {
		t.Fatal("context help is wrong")
	}
}

func TestVersionAndDoctorStayLocalWhenOffline(t *testing.T) {
	b := backend{connect: func(context.Context) (agentclient.Application, control.Hello, error) {
		return agentclient.Application{}, control.Hello{}, agentclient.ErrAgentAbsent
	}}
	for _, cmd := range []string{"version --agent", "--version --agent", "doctor", "status"} {
		code := 0
		if cmd == "doctor" || cmd == "status" {
			code = 3
		}
		line := invokeJSON(t, b, cmd, code)
		if !strings.Contains(line, "offline") || (cmd != "status" && !strings.Contains(line, releaseversion.CurrentVersion)) || (code == 3 && !strings.Contains(line, "hypomux-cli agent start")) {
			t.Fatal(line)
		}
	}
	for _, tc := range []struct {
		err  error
		code int
		want string
	}{{control.VersionError(), 2, "version"}, {control.Failure("forbidden", "disabled"), 4, "forbidden"}, {control.Failure("peer", "peer"), 4, "peer"}} {
		b.connect = func(context.Context) (agentclient.Application, control.Hello, error) {
			return agentclient.Application{}, control.Hello{}, tc.err
		}
		if got := invokeJSON(t, b, "doctor", tc.code); !strings.Contains(got, tc.want) || !strings.Contains(got, `"ready":false`) {
			t.Fatal(got)
		}
	}
}

func TestVersionAndDoctorOnline(t *testing.T) {
	for _, tc := range []struct {
		version string
		cleanup bool
		code    int
	}{{releaseversion.CurrentVersion, false, 0}, {"0.1.0", false, 2}, {releaseversion.CurrentVersion, true, 8}} {
		app := testApplication("agent", func(r control.Request) (any, *control.Error) {
			switch r.Method {
			case "version":
				return control.AgentVersion{Agent: tc.version, CoreConnected: true, Core: "dev"}, nil
			case "status":
				s := watchSample(1)
				s.CleanupPending = tc.cleanup
				return s, nil
			default:
				return nil, control.Failure("invalid", "unexpected")
			}
		})
		b := testBackend(app, "hello", "version", "status")
		line := invokeJSON(t, b, "doctor", tc.code)
		if !strings.Contains(line, `"core_version":"dev"`) || strings.Contains(line, `"ready":true`) != (tc.code == 0) {
			t.Fatal(line)
		}
	}
}

func TestDiagnosticDispatchAndTypedResults(t *testing.T) {
	for _, tc := range []struct{ cmd, method, raw, expect string }{
		{"proxy show", "proxy.show", `{"phase":"running","mode":"proxy","active":true,"stale":false,"system_proxy_takeover":false,"http_port":9001,"socks_port":9002,"password":"secret"}`, `"http_port":9001`},
		{"diagnose --latest", "diagnostics.summary", `{"state":"idle","results":[],"target_ip":"secret"}`, `"state":"idle"`},
		{"diagnostics latest", "diagnostics.summary", `{"state":"idle","results":[]}`, `"state":"idle"`},
		{"diagnose --adapter link-a --adapter link-b", "diagnostics.probe", `{"state":"completed","completed_at":"2026-12-01T00:00:00Z","completed":2,"total":2,"results":[{"id":"link-a","status":"available","address":"secret"},{"id":"link-b","status":"limited"}]}`, `"status":"limited"`},
		{"preflight", "tun.check", `{"available":true,"ready":false,"issues":[{"code":"no_adapter","level":"blocker","detail":"secret"}],"checked_at":"2026-12-01T00:00:00Z","selected":[],"confirmation_id":"secret"}`, `"code":"no_adapter"`},
		{"report", "report", `{"version":{"agent_version":"1.0.0"},"status":{"mode":"tun","phase":"running","strategy":"weighted","sampled_at":"2026-12-01T00:00:00Z","connectivity":"unverified","reason":"secret"},"diagnostics":{"state":"idle","results":[]},"adapters":[],"issues":[],"logs":"secret"}`, `"connectivity":"unverified"`},
	} {
		app := testApplication("current", func(r control.Request) (any, *control.Error) {
			if r.Method != tc.method || r.AgentID != "current" {
				t.Errorf("wrong request %+v", r)
			}
			if r.Method == "diagnostics.probe" {
				if len(r.Params) != 1 || string(r.Params[0]) != `["link-a","link-b"]` {
					t.Errorf("bad selection %+v", r.Params)
				}
			} else if len(r.Params) != 0 {
				t.Error("unexpected parameters", r.Params)
			}
			return json.RawMessage(tc.raw), nil
		})
		b := testBackend(app, tc.method)
		result := invokeJSON(t, b, tc.cmd, 0)
		if strings.Contains(result, "secret") || !strings.Contains(result, tc.expect) || !strings.Contains(result, `"agentID":"current"`) {
			t.Fatal(result)
		}
		var w, e bytes.Buffer
		if code := runWithBackend(t.Context(), strings.Fields(tc.cmd), &w, &e, b); code != 0 || w.Len() == 0 || strings.Contains(w.String(), "secret") || strings.Contains(e.String(), "确认框") != (tc.method == "diagnostics.probe") {
			t.Fatal(code, w.String(), e.String())
		}
	}
}

func TestObservationRejectsEmptyAndInactivePorts(t *testing.T) {
	for _, cmd := range []string{"proxy show", "diagnose", "diagnose --latest", "report", "preflight", "status"} {
		o, _ := parse(strings.Fields(cmd))
		b := testBackend(testApplication("agent", func(control.Request) (any, *control.Error) { return json.RawMessage("{}"), nil }), o.command.method)
		if got := invokeJSON(t, b, cmd, 7); !strings.Contains(got, `"code":"protocol"`) {
			t.Fatal(got)
		}
	}
	p := proxyData{Mode: "proxy", Phase: "stopped", HTTPPort: 8000}
	if p.validate() == nil {
		t.Fatal("inactive ports exposed")
	}
}

func TestObservationRejectsMissingDecisions(t *testing.T) {
	for _, tc := range []struct{ cmd, method, raw string }{
		{"proxy show", "proxy.show", `{"phase":"running","mode":"proxy","stale":false,"system_proxy_takeover":false}`},
		{"proxy show", "proxy.show", `{"phase":"running","mode":"proxy","active":true,"stale":false,"http_port":9001,"socks_port":9002}`},
		{"proxy show", "proxy.show", `{"phase":"running","mode":"proxy","active":true,"stale":null,"system_proxy_takeover":true,"http_port":9001,"socks_port":9002}`},
		{"preflight", "tun.check", `{"available":true,"issues":[],"checked_at":"2026-12-01T00:00:00Z","selected":[]}`},
		{"preflight", "tun.check", `{"available":true,"ready":null,"issues":[],"checked_at":"2026-12-01T00:00:00Z","selected":[]}`},
	} {
		app := testApplication("agent", func(control.Request) (any, *control.Error) { return json.RawMessage(tc.raw), nil })
		if line := invokeJSON(t, testBackend(app, tc.method), tc.cmd, 7); !strings.Contains(line, `"code":"protocol"`) {
			t.Fatal(line)
		}
	}
}

func TestTrafficWatchPerAdapterCountAndDedup(t *testing.T) {
	var calls atomic.Int32
	app := testApplication("agent", func(r control.Request) (any, *control.Error) {
		index := int(calls.Add(1)) - 1
		if index > 2 || r.Method != "traffic.wait" {
			return nil, control.Failure("invalid", "unexpected call")
		}
		seq := []uint64{1, 1, 3}[index]
		sample := watchSample(seq)
		valid := index == 2
		sample.SampleValid = &valid
		return control.TrafficSnapshot{AutomationStatus: control.AutomationStatus(sample), Adapters: []linkData{{ID: "link-a", Kind: "wifi", Weight: 1, SampleValid: &valid, SampledAt: sample.SampledAt, Health: "healthy"}}}, nil
	})
	var w, e bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	code := runWithBackend(ctx, strings.Fields("traffic watch --per-adapter --count=2 --json"), &w, &e, testBackend(app, "status", "traffic", "traffic.wait"))
	lines := strings.Split(strings.TrimSpace(w.String()), "\n")
	if code != 0 || len(lines) != 2 || calls.Load() != 3 || !strings.Contains(lines[0], `"sample_valid":false`) || !strings.Contains(lines[1], `"sample_valid":true`) || !strings.Contains(lines[1], `"skippedSequences":"1"`) || e.Len() > 0 {
		t.Fatal(code, w.String(), e.String())
	}
	old := testBackend(app, "status")
	if result := invokeJSON(t, old, "traffic watch --per-adapter --count=1", 2); !strings.Contains(result, `"code":"version"`) {
		t.Fatal(result)
	}
}
