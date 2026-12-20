package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func testAgent(t *testing.T, approve func(context.Context, string) bool) *Agent {
	t.Helper()
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	a, err := New(Host{Approve: approve, Show: func() error { return nil }, Quit: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}
func reqFor(a *Agent, method string, params ...any) control.Request {
	r, _ := control.NewRequest(method, params...)
	r.AgentID = a.router.id
	return r
}
func ask(a *Agent, role control.Role, r control.Request) control.Response {
	return a.Handle(context.Background(), control.Peer{Role: role, PID: 1234}, r)
}
func TestAgentRoleBoundariesAndLimitedProjection(t *testing.T) {
	a := testAgent(t, nil)
	var hello control.Hello
	resp := ask(a, control.MCP, reqFor(a, "hello"))
	if err := json.Unmarshal(resp.Result, &hello); err != nil || !slices.Equal(hello.Methods, []string{"hello", "links", "status"}) {
		t.Fatal(hello, err)
	}
	for _, method := range []string{"agent.quit", "agent.show", "state.view", "config.get", "settings.patch", "hotspot.session", "diagnostics.export", "adapters.allow", "network.start", "network.stop", "scheduling.set", "operation.get"} {
		out := ask(a, control.MCP, reqFor(a, method))
		if out.Error == nil || out.Error.Code != "forbidden" {
			t.Fatal(method, out)
		}
	}
	for _, role := range []control.Role{control.CLI, control.MCP} {
		resp = ask(a, role, reqFor(a, "status"))
		if resp.Error != nil || strings.Contains(string(resp.Result), "reason") {
			t.Fatal(resp.Error)
		}
		if out := ask(a, role, reqFor(a, "config.get")); out.Error == nil || out.Error.Code != "forbidden" {
			t.Fatal(out)
		}
	}
	a1 := a.linkID("private adapter")
	if strings.Contains(a1, "private") || a1 != a.linkID("private adapter") || a1 == a.linkID("another") {
		t.Fatal("unstable or exposed ID")
	}
	bad := control.Operation{Error: control.Failure("execution", "sensitive DNS endpoint")}
	if strings.Contains(projectOperation(control.CLI, bad).Error.Message, "sensitive") || bad.Error.Message != "sensitive DNS endpoint" {
		t.Fatal("wrong error projection")
	}
}
func TestAgentApprovalBindsPlanButIgnoresLanguageAndReplaysOnce(t *testing.T) {
	var calls atomic.Int32
	var a *Agent
	a = testAgent(t, func(_ context.Context, text string) bool {
		if !strings.Contains(text, "cli") || !strings.Contains(text, "1234") {
			t.Error("no origin")
		}
		calls.Add(1)
		_, err := a.Settings.UpdateFields(services.AppSettings{Language: "en"}, []string{"language"})
		if err != nil {
			t.Error(err)
		}
		return true
	})
	stale := reqFor(a, "scheduling.set", "weighted", false)
	stale.AgentID = "old"
	if out := ask(a, control.CLI, stale); out.Error == nil || out.Error.Code != "stale" {
		t.Fatal(out)
	}
	if out := ask(a, control.CLI, reqFor(a, "scheduling.set", "weighted", true)); out.Error != nil || calls.Load() != 0 {
		t.Fatal(out)
	}
	r := reqFor(a, "scheduling.set", "weighted", false)
	out := ask(a, control.CLI, r)
	if out.Error != nil {
		t.Fatal(out.Error)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	op, err := a.operations.Get(ctx, control.CLI, r.ID, true)
	if err != nil || op.State != "succeeded" || a.Settings.Cached().Strategy != "weighted" {
		t.Fatal(op, err)
	}
	if out = ask(a, control.CLI, r); out.Error != nil || calls.Load() != 1 {
		t.Fatal(out, calls.Load())
	}
	r.Params[0] = json.RawMessage(`"latency-first"`)
	if out = ask(a, control.CLI, r); out.Error == nil || out.Error.Code != "conflict" || calls.Load() != 1 {
		t.Fatal(out)
	}
}
func TestAgentRejectsConsentAfterNetworkEdit(t *testing.T) {
	var a *Agent
	a = testAgent(t, func(_ context.Context, _ string) bool {
		_, err := a.Settings.UpdateFields(services.AppSettings{HTTPPort: 12345}, []string{"http_port"})
		if err != nil {
			t.Fatal(err)
		}
		return true
	})
	resp := ask(a, control.CLI, reqFor(a, "scheduling.set", "weighted", false))
	if resp.Error == nil || resp.Error.Code != "stale" || a.operations.Current().ID != "" {
		t.Fatal(resp)
	}
}
func TestDisablingAutomationInvalidatesPendingConsent(t *testing.T) {
	waiting := make(chan struct{})
	a := testAgent(t, func(ctx context.Context, _ string) bool { close(waiting); <-ctx.Done(); return true })
	done := make(chan control.Response, 1)
	go func() { done <- ask(a, control.CLI, reqFor(a, "scheduling.set", "weighted", false)) }()
	select {
	case <-waiting:
	case <-time.After(3 * time.Second):
		t.Fatal("no approval")
	}
	out := ask(a, control.Desktop, reqFor(a, "config.patch", services.AppSettings{DisableExternalControl: true}, []string{"disable_external_control"}))
	if out.Error != nil {
		t.Fatal(out.Error)
	}
	select {
	case resp := <-done:
		if resp.Error == nil || a.operations.Current().ID != "" {
			t.Fatal(resp)
		}
	case <-time.After(time.Second):
		t.Fatal("confirmation not canceled")
	}
	for _, role := range []control.Role{control.CLI, control.MCP} {
		if resp := ask(a, role, reqFor(a, "status")); resp.Error == nil || resp.Error.Code != "forbidden" {
			t.Fatal(resp)
		}
	}
	if resp := ask(a, control.Desktop, reqFor(a, "state.get")); resp.Error != nil {
		t.Fatal(resp)
	}
}
