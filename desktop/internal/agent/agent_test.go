package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func testAgent(t *testing.T, approve func(context.Context, string) bool) *Agent {
	t.Helper()
	return testAgentInProfile(t, t.TempDir(), approve)
}

func testAgentInProfile(t *testing.T, dir string, approve func(context.Context, string) bool) *Agent {
	t.Helper()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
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

func TestFailedInteractiveExitKeepsClientsAndPermitsRetry(t *testing.T) {
	a := testAgent(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	waiting := make(chan control.Response, 1)
	wait := reqFor(a, "agent.wait")
	go func() { waiting <- a.Handle(ctx, control.Peer{Role: control.Desktop}, wait) }()
	failure := errors.New("injected cleanup failure")
	err := a.shutdown(true, func() error {
		if a.State().Snapshot.Phase != "stopping" {
			t.Error("cleanup not reflected in tray status")
		}
		if out := ask(a, control.Desktop, reqFor(a, "network.start", "proxy")); out.Error == nil || out.Error.Code != "busy" {
			t.Error("accepted start during cleanup", out.Error)
		}
		return failure
	})
	if !errors.Is(err, failure) || a.closing.Load() || a.draining.Load() {
		t.Fatal("lost retry path", err)
	}
	select {
	case <-a.quitSignal:
		t.Fatal("told UI to quit before cleanup succeeded")
	default:
	}
	if out := ask(a, control.Desktop, reqFor(a, "state.view")); out.Error != nil {
		t.Fatal(out.Error)
	}
	if _, err := a.Command(ctx, false, "proxy"); err != nil {
		t.Fatal("tray stop could not retry", err)
	}
	if err := a.TryClose(); err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-waiting:
		if string(out.Result) != "true" && (out.Error == nil || out.Error.Code != "closing") {
			t.Fatalf("wrong quit notification: %+v", out)
		}
	case <-ctx.Done():
		t.Fatal("quit notification lost")
	}
}
func ask(a *Agent, role control.Role, r control.Request) control.Response {
	return a.Handle(context.Background(), control.Peer{Role: role, PID: 1234}, r)
}

func TestAutomationRevocationPreservesOnlyAcceptedRequestID(t *testing.T) {
	a := testAgent(t, nil)
	delete(a.router.routes, "network.stop")
	a.router.register("network.stop", func(_ context.Context, p control.Peer, req control.Request) (any, error) {
		op, err := a.operations.Submit(p.Role, req, func(context.Context) (any, error) {
			return map[string]string{"phase": "stopped"}, nil
		})
		if err != nil {
			return nil, err
		}
		_, err = a.Settings.UpdateFields(config.Settings{DisableExternalControl: true}, []string{"disable_external_control"})
		return op, err
	}, control.CLI)
	req := reqFor(a, "network.stop")
	out := ask(a, control.CLI, req)
	if out.Error == nil || out.Error.Code != "pending" || out.Error.OperationID != req.ID || len(out.Result) != 0 {
		t.Fatalf("expected only acceptance acknowledgement, got %+v", out)
	}
	out = ask(a, control.CLI, reqFor(a, "operation.get", req.ID, false))
	if out.Error == nil || out.Error.Code != "forbidden" || len(out.Result) != 0 {
		t.Fatalf("operation result visible after revocation: %+v", out)
	}
}

func TestSchedulingReplyAlreadyVisibleToOtherClients(t *testing.T) {
	a := testAgent(t, nil)
	for _, change := range []struct {
		method, mode, strategy string
		value                  any
	}{
		{"adapters.schedule", "tun", "latency-first", "latency-first"},
		{"adapters.save", "proxy", "weighted", true},
	} {
		req := reqFor(a, change.method, change.mode, change.value, []services.AdapterView{})
		if out := ask(a, control.Desktop, req); out.Error != nil {
			t.Fatal(out.Error)
		}
		snap := a.State().Snapshot
		if snap.Mode != change.mode || snap.Strategy != change.strategy || snap.Weighted != (change.strategy == "weighted") {
			t.Fatalf("stale status after %s: %+v", change.method, snap)
		}
		out := ask(a, control.CLI, reqFor(a, "status"))
		var status struct {
			Strategy string `json:"strategy"`
		}
		if out.Error != nil || json.Unmarshal(out.Result, &status) != nil || status.Strategy != change.strategy {
			t.Fatalf("CLI saw a different strategy: %s, %v", out.Result, out.Error)
		}
	}
}

func TestAgentPreservesControlVersionAndRoleCapabilities(t *testing.T) {
	a := testAgent(t, nil)
	wrong := reqFor(a, "network.stop")
	wrong.Version++
	if out := ask(a, control.Desktop, wrong); out.Error == nil || out.Error.Code != "version" || out.Version != control.Version || out.ID != wrong.ID {
		t.Fatal("missing version error", out)
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "protocol", "control", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Version    int                       `json:"version"`
		MaxFrame   int                       `json:"max_frame_bytes"`
		MaxMessage int                       `json:"max_message_bytes"`
		Methods    map[control.Role][]string `json:"methods_by_role"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	roles := []control.Role{control.Desktop, control.CLI, control.MCP, control.Launcher}
	if manifest.Version != control.Version || manifest.MaxFrame != control.MaxFrame || manifest.MaxMessage != control.MaxMessage || len(manifest.Methods) != len(roles) {
		t.Fatal("control protocol limits or roles drifted from the manifest")
	}
	for _, role := range roles {
		methods := manifest.Methods[role]
		resp := ask(a, role, reqFor(a, "hello"))
		var hello control.Hello
		if resp.Error != nil || json.Unmarshal(resp.Result, &hello) != nil || hello.AgentID != resp.AgentID || hello.Role != role ||
			hello.MaxFrame != control.MaxFrame || !slices.Equal(hello.Methods, methods) {
			t.Fatalf("%s: unexpected handshake %+v, %v", role, hello, resp.Error)
		}
	}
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
		_, err := a.Settings.UpdateFields(config.Settings{Language: "en"}, []string{"language"})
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
		_, err := a.Settings.UpdateFields(config.Settings{HTTPPort: 12345}, []string{"http_port"})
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
	out := ask(a, control.Desktop, reqFor(a, "config.patch", map[string]bool{"disable_external_control": true}, []string{"disable_external_control"}))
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

func TestPendingLifecycleImmediatelyVisibleAcrossObservers(t *testing.T) {
	a := testAgent(t, nil)
	// Hold the sampler still. A transition must wake state.wait even if
	// a Core status call has yet to return.
	a.cancel()
	a.workers.Wait()
	initial := a.State()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	start := reqFor(a, "network.start", "proxy")
	_, err := a.operations.Submit(control.Desktop, start, func(c context.Context) (any, error) {
		close(started)
		<-release
		return nil, c.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case <-started:
	}
	resp := a.Handle(ctx, control.Peer{Role: control.Desktop}, reqFor(a, "state.wait", initial.Sequence))
	var next observe.View
	if err := json.Unmarshal(resp.Result, &next); err != nil || next.Sequence == initial.Sequence || next.Snapshot.Phase != "starting" {
		t.Fatal(next, resp.Error, err)
	}
	stop := reqFor(a, "network.stop")
	if _, err := a.operations.Submit(control.Launcher, stop, func(context.Context) (any, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if snap := a.State().Snapshot; snap.Phase != "stopping" {
		t.Fatal(snap)
	}
	var state status
	for _, role := range []control.Role{control.CLI, control.MCP} {
		out := ask(a, role, reqFor(a, "status"))
		if err := json.Unmarshal(out.Result, &state); err != nil || state.Phase != "stopping" {
			t.Fatal(role, out.Error, state, err)
		}
	}
	if raw := a.state.Read().Snapshot; raw.Phase != initial.Snapshot.Phase || raw.SampledAt != initial.Snapshot.SampledAt {
		t.Fatal("projection overwrote the last real sample")
	}
}

func TestLocalCommandInvalidatesAnOlderPrompt(t *testing.T) {
	opened := make(chan struct{})
	a := testAgent(t, func(ctx context.Context, _ string) bool {
		close(opened)
		<-ctx.Done()
		// A native prompt can finish at the same time as a local command.
		return true
	})
	result := make(chan control.Response, 1)
	go func() { result <- ask(a, control.CLI, reqFor(a, "network.start")) }()
	select {
	case <-opened:
	case <-time.After(time.Second):
		t.Fatal("no prompt")
	}
	_, err := a.localCommand(t.Context(), func() (control.Operation, error) { return control.Operation{}, nil })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-result:
		if out.Error == nil || out.Error.Code != "denied" || a.operations.Current().ID != "" {
			t.Fatal(out)
		}
	case <-time.After(time.Second):
		t.Fatal("old approval is still active")
	}
}
