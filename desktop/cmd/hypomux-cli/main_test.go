package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestCommandSurface(t *testing.T) {
	for cmd, want := range map[string]string{
		"start --wait": "network.start", "stop --json": "network.stop",
		"traffic watch": "status", "adapters list": "links", "capabilities": "hello",
		"scheduling set --strategy latency-first --dry-run": "scheduling.set", "operation get abc --wait": "operation.get",
		"traffic watch --count=2 --duration=15s": "status", "start --agent-id=a --operation-id=unique_id-1": "network.start",
		"operation get --operation-id=--legacy-id --wait --timeout=5s": "operation.get",
		"operation get abc --agent-id=a --expected-strategy weighted":  "operation.get",
	} {
		o, err := parse(strings.Fields(cmd))
		if err != nil || o.command.method != want {
			t.Fatal(cmd, o, err)
		}
		if o.dry && o.mutation() {
			t.Fatal("dry run accepted as task")
		}
	}
	for _, bad := range []string{"start --yes", "stop --dry-run", "agent quit", "start --timeout -1s", "start --mode tun", "scheduling set", "config.get", "status --strategy=", "status --timeout 1s --timeout 2s", "status --agent-id old", "operation get --version", "version --version"} {
		if _, err := parse(strings.Fields(bad)); err == nil {
			t.Fatal("unsupported command accepted", bad)
		}
	}
	if _, err := parse([]string{"agent start"}); err == nil {
		t.Fatal("one argument parsed as a two-word command")
	}
	for _, bad := range []string{
		"stop --operation-id=id", "stop --agent-id=a --operation-id=路径", "stop --agent-id=a --operation-id=bad/id",
		"operation get abc --agent-id=a --operation-id=id", "operation get --wait", "scheduling set --strategy weighted --dry-run --agent-id=a --operation-id=id",
		"traffic watch --count=0", "traffic watch --count=1000001", "traffic watch --duration=0s", "traffic watch --duration=25h",
		"status --count=1", "status --duration=5s", "status --agent", "commands --agent",
		"operation current --operation-id=bad", "operation current --expected-strategy weighted --agent-id=a",
		"configure --mode tun --dry-run --agent-id=a --operation-id=id", "diagnose --agent-id=a --operation-id=id",
		"operation get abc --expected-strategy weighted", "operation get abc --agent-id=a --expected-strategy invalid",
		"stop --agent-id=a --expected-strategy weighted", "--expected-strategy weighted",
	} {
		if _, err := parse(strings.Fields(bad)); err == nil {
			t.Errorf("unsupported command accepted: %s", bad)
		}
	}
}

func TestScriptErrorsAreUnpollutedJSON(t *testing.T) {
	var out, logs bytes.Buffer
	if code := run(context.Background(), []string{"start", "--yes", "--json"}, &out, &logs); code != 2 {
		t.Fatal(code)
	}
	if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"code":"invalid"`) || logs.Len() != 0 {
		t.Fatal(out.String(), logs.String())
	}
}

func TestVersionWorksOffline(t *testing.T) {
	for _, command := range []string{"version", "--version"} {
		var stdout, stderr bytes.Buffer
		code := runWithBackend(t.Context(), []string{command, "--json"}, &stdout, &stderr, backend{})
		var result struct {
			Schema int         `json:"schemaVersion"`
			Status string      `json:"status"`
			Data   versionData `json:"data"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil ||
			code != 0 || stderr.Len() != 0 || result.Schema != 1 ||
			result.Status != "ok" || result.Data.Version != version {
			t.Fatal(command, code, stdout.String(), stderr.String(), err)
		}
	}
}

func TestOfflineCommandCatalogDescribesEffects(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runWithBackend(t.Context(), []string{"commands", "--json"}, &stdout, &stderr, backend{})
	var result struct {
		Schema int     `json:"schemaVersion"`
		Status string  `json:"status"`
		Data   catalog `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil ||
		code != 0 || stderr.Len() != 0 || result.Schema != 1 || result.Status != "ok" {
		t.Fatal(code, stdout.String(), stderr.String(), err)
	}
	want := map[string]string{
		"version": "local", "commands": "local", "skill": "local", "agent start": "start-agent",
		"doctor": "read", "permissions": "read", "config show": "read", "configure": "preview-or-write",
		"mode set": "preview-or-write", "adapters select": "preview-or-write", "adapters weight": "preview-or-write",
		"gateway status": "read", "steam status": "read", "rules list": "read", "hotspot status": "read",
		"hotspot start": "preview-or-write", "hotspot stop": "preview-or-write", "nat status": "read",
		"nat detect": "probe", "nat firewall": "read", "wfp status": "read", "proxy show": "read",
		"diagnose": "probe", "diagnose --latest": "read", "diagnostics latest": "read",
		"preflight": "read", "report": "read", "operation current": "read",
		"status": "read", "capabilities": "read", "adapters list": "read", "traffic watch": "read", "traffic summary": "read",
		"start": "write", "stop": "write", "scheduling set": "preview-or-write", "operation get": "read",
	}
	for _, entry := range result.Data.Commands {
		if want[entry.Command] != entry.Effect || entry.Usage == "" || entry.Description == "" ||
			entry.Streaming != (entry.Command == "traffic watch") || strings.Join(entry.Argv, " ") != entry.Command ||
			entry.Options == nil || entry.Positionals == nil {
			t.Fatalf("invalid catalog entry: %+v", entry)
		}
		if entry.Command == "scheduling set" {
			find := func(name string) catalogOption {
				for _, opt := range entry.Options {
					if opt.Name == name {
						return opt
					}
				}
				t.Fatalf("missing option %s", name)
				return catalogOption{}
			}
			strategy, operationID := find("--strategy"), find("--operation-id")
			if entry.Approval != "local-user" || entry.PreviewOption != "--dry-run" || !strategy.Required || !slices.Equal(strategy.Values, control.SchedulingStrategies()) ||
				operationID.Requires != "--agent-id" || !operationID.WriteOnly {
				t.Fatalf("invalid scheduling contract: %+v", entry)
			}
		}
		if entry.Command == "operation get" {
			if !slices.Equal(entry.ExactlyOneOf, []string{"operationID", "--operation-id"}) {
				t.Fatalf("missing operation ID alternatives: %+v", entry)
			}
			if !slices.ContainsFunc(entry.Options, func(opt catalogOption) bool {
				return opt.Name == "--expected-strategy" && opt.Type == "enum" && opt.Requires == "--agent-id" &&
					slices.Equal(opt.Values, control.SchedulingStrategies())
			}) {
				t.Fatalf("missing recovery strategy option: %+v", entry)
			}
		}
		delete(want, entry.Command)
	}
	if len(want) != 0 || !slices.Equal(result.Data.SchedulingStrategies, control.SchedulingStrategies()) {
		t.Fatal(want, result.Data.SchedulingStrategies)
	}
}

func TestAgentStartLaunchesAfterBusyAgentLeaves(t *testing.T) {
	attempts, launches := 0, 0
	b := backend{
		connect: func(ctx context.Context) (agentclient.Application, control.Hello, error) {
			attempts++
			switch attempts {
			case 1:
				return agentclient.Application{}, control.Hello{}, control.Failure("busy", "closing")
			case 2:
				return agentclient.Application{}, control.Hello{}, agentclient.ErrAgentAbsent
			default:
				return testBackend(agentclient.Application{AgentID: "new"}, "hello").connect(ctx)
			}
		},
		start: func(context.Context) (<-chan error, error) {
			launches++
			return nil, nil
		},
	}
	var out, logs bytes.Buffer
	code := runWithBackend(t.Context(), []string{"agent", "start", "--json", "--timeout", "1s"}, &out, &logs, b)
	if code != 0 || attempts != 3 || launches != 1 || !strings.Contains(out.String(), `"agent_id":"new"`) {
		t.Fatal(code, attempts, launches, out.String(), logs.String())
	}
}

func TestOperationQueryRetainsReceiptWhenAgentIsOffline(t *testing.T) {
	var out, logs bytes.Buffer
	b := backend{connect: func(context.Context) (agentclient.Application, control.Hello, error) {
		return agentclient.Application{}, control.Hello{}, agentclient.ErrAgentAbsent
	}}
	code := runWithBackend(t.Context(), []string{"operation", "get", "operation", "--agent-id", "agent", "--json"}, &out, &logs, b)
	if code != 3 || !strings.Contains(out.String(), `"agentID":"agent"`) || !strings.Contains(out.String(), `"operationID":"operation"`) {
		t.Fatal(code, out.String(), logs.String())
	}
}

func TestCommandOptionsRequireSubcommand(t *testing.T) {
	for _, option := range []string{"--wait", "--dry-run", "--strategy=weighted", "--agent-id=agent", "--operation-id=op", "--count=2", "--duration=5s"} {
		var out, logs bytes.Buffer
		if code := runWithBackend(t.Context(), []string{option, "--json"}, &out, &logs, backend{}); code != 2 ||
			!strings.Contains(out.String(), `"code":"invalid"`) || logs.Len() != 0 {
			t.Fatal(option, code, out.String(), logs.String())
		}
	}
	for _, args := range [][]string{nil, {"--help", "--wait"}} {
		if o, err := parse(args); err != nil || !o.help {
			t.Fatal(args, o, err)
		}
	}
}

func TestAgentStartWaitsForExistingBusyAgent(t *testing.T) {
	attempts := 0
	b := backend{connect: func(ctx context.Context) (agentclient.Application, control.Hello, error) {
		attempts++
		if attempts == 1 {
			return agentclient.Application{}, control.Hello{}, control.Failure("busy", "initializing")
		}
		return testBackend(agentclient.Application{AgentID: "existing"}, "hello").connect(ctx)
	}, start: func(context.Context) (<-chan error, error) {
		t.Fatal("started a second agent")
		return nil, nil
	}}
	var out, logs bytes.Buffer
	if code := runWithBackend(t.Context(), []string{"agent", "start", "--json"}, &out, &logs, b); code != 0 ||
		attempts != 2 || !strings.Contains(out.String(), `"agent_id":"existing"`) {
		t.Fatal(code, attempts, out.String(), logs.String())
	}
}

func testApplication(id string, reply func(control.Request) (any, *control.Error)) agentclient.Application {
	return agentclient.Application{AgentID: id, Client: agentclient.Client{Dial: func(context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			var r control.Request
			if control.ReadMessage(server, &r) != nil {
				return
			}
			value, detail := reply(r)
			var raw json.RawMessage
			if detail == nil {
				raw, _ = json.Marshal(value)
			}
			_ = control.WriteMessage(server, control.Response{Version: control.Version, ID: r.ID, AgentID: id, Result: raw, Error: detail})
		}()
		return client, nil
	}}}
}

func testBackend(app agentclient.Application, methods ...string) backend {
	return backend{connect: func(context.Context) (agentclient.Application, control.Hello, error) {
		return app, control.Hello{AgentID: app.AgentID, Role: control.CLI, Methods: methods}, nil
	}}
}

func TestAgentStartOnlyLaunchesWhenPipeIsAbsent(t *testing.T) {
	o, err := parse([]string{"agent", "start"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		err    error
		launch bool
		code   int
	}{
		{agentclient.ErrAgentAbsent, true, 7},
		{control.VersionError(), false, 2},
		{control.Failure("forbidden", "disabled"), false, 4},
		{control.Failure("closing", "closing"), false, 5},
		{agentclient.ErrInterrupted, false, 7},
		{context.DeadlineExceeded, false, 7},
	} {
		launched := false
		b := backend{
			connect: func(context.Context) (agentclient.Application, control.Hello, error) {
				return agentclient.Application{}, control.Hello{}, tc.err
			},
			start: func(context.Context) (<-chan error, error) {
				launched = true
				exited := make(chan error, 1)
				exited <- errors.New("configuration initialization failed")
				return exited, nil
			},
		}
		got := command(t.Context(), b, o)
		if launched != tc.launch || exitCode(got.Error) != tc.code {
			t.Fatalf("probe %v, launched %v, result %+v", tc.err, launched, got)
		}
		if tc.launch && !strings.Contains(got.Error.Message, "configuration initialization failed") {
			t.Fatal(got.Error)
		}
	}
}

func TestAgentStartWaitsForHandshake(t *testing.T) {
	o, err := parse([]string{"agent", "start", "--timeout=1s"})
	if err != nil {
		t.Fatal(err)
	}
	started := false
	b := backend{
		connect: func(ctx context.Context) (agentclient.Application, control.Hello, error) {
			if !started {
				return agentclient.Application{}, control.Hello{}, agentclient.ErrAgentAbsent
			}
			return testBackend(agentclient.Application{AgentID: "ready"}, "hello", "status").connect(ctx)
		},
		start: func(context.Context) (<-chan error, error) {
			started = true
			return make(chan error), nil
		},
	}
	got := command(t.Context(), b, o)
	if data, ok := got.Data.(capabilities); got.Error != nil || !ok || data.AgentID != "ready" {
		t.Fatal(got)
	}
}

func TestCommandHelpAndCapabilitiesUseCLICommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := runWithBackend(t.Context(), []string{"status", "--help"}, &stdout, &stderr, backend{})
	if code != 0 || !strings.Contains(stdout.String(), "hypomux-cli status") || strings.Contains(stdout.String(), "hypomux-cli stop") {
		t.Fatal(code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	code = runWithBackend(t.Context(), []string{"capabilities", "--json"}, &stdout, &stderr,
		testBackend(agentclient.Application{AgentID: "agent"}, "hello", "links"))
	if code != 0 || !strings.Contains(stdout.String(), `"adapters list"`) || strings.Contains(stdout.String(), `"traffic watch"`) {
		t.Fatal(code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), `"availableCommands":["version","commands","skill","doctor","agent start","capabilities","permissions","adapters list"]`) {
		t.Fatal(stdout.String())
	}
}

func TestCallerCanRecoverPinnedOperationAfterLostAcknowledgement(t *testing.T) {
	const id, instance = "--persisted-id", "instance-a"
	var submitted, queries atomic.Int32
	app := testApplication(instance, func(req control.Request) (any, *control.Error) {
		if req.Method != "operation.get" || req.AgentID != instance || len(req.Params) != 2 || string(req.Params[0]) != `"--persisted-id"` {
			t.Errorf("invalid reconciliation request: %+v", req)
			return nil, control.Failure("invalid", "bad query")
		}
		if queries.Add(1) == 1 {
			return nil, control.Failure("busy", "first lookup unavailable")
		}
		now := time.Now()
		return control.Operation{ID: id, Method: "network.stop", State: "succeeded", Started: now, Finished: &now,
			Result: json.RawMessage(`{"phase":"stopped","mode":"proxy","strategy":"weighted","sampled_at":"2026-12-01T00:00:00Z"}`)}, nil
	})
	dial := app.Client.Dial
	firstDial := true
	app.Client.Dial = func(ctx context.Context) (net.Conn, error) {
		if !firstDial {
			return dial(ctx)
		}
		firstDial = false
		conn, peer := net.Pipe()
		go func() {
			defer peer.Close()
			var req control.Request
			if err := control.ReadMessage(peer, &req); err != nil || req.AgentID != instance || req.ID != id || req.Method != "network.stop" {
				t.Errorf("invalid submit: %+v, %v", req, err)
				return
			}
			submitted.Add(1)
			// Disconnect after reading the request, before the caller gets a receipt.
		}()
		return conn, nil
	}
	run := func(b backend, args []string, expected int) output {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := runWithBackend(t.Context(), args, &stdout, &stderr, b)
		var res output
		if err := json.Unmarshal(stdout.Bytes(), &res); err != nil || code != expected || res.ExitCode != code || stderr.Len() != 0 {
			t.Fatalf("exit=%d want=%d stdout=%s stderr=%s decode=%v", code, expected, stdout.String(), stderr.String(), err)
		}
		return res
	}
	args := []string{"stop", "--agent-id=" + instance, "--operation-id=" + id, "--json"}
	b := testBackend(app, "network.stop", "operation.get")
	if stale := run(testBackend(agentclient.Application{AgentID: "replacement"}), args, 5); stale.Error.Code != "stale" ||
		stale.Acceptance != "" || stale.Next == nil || stale.Next.Action != "read-status" {
		t.Fatalf("unexpected replacement response: %+v", stale)
	}
	pending := run(b, args, 6)
	if pending.Next == nil || pending.Next.Action != "query-operation" || pending.OperationID != id ||
		pending.AgentID != instance || pending.Acceptance != "unknown" {
		t.Fatalf("unexpected lost-ack response: %+v", pending)
	}
	completed := run(b, append(pending.Next.Argv, "--wait", "--timeout=5s"), 0)
	if completed.Status != "succeeded" || completed.OperationID != id || completed.Acceptance != "accepted" ||
		completed.StartedAt == nil || completed.FinishedAt == nil || completed.Next != nil || submitted.Load() != 1 || queries.Load() != 2 {
		t.Fatalf("unexpected reconciled response: %+v", completed)
	}
}

func TestOperationStatesAndAgentIdentityReachCLIOutput(t *testing.T) {
	app := testApplication("current", func(r control.Request) (any, *control.Error) {
		id := r.ID
		if r.Method == "operation.get" {
			id = "original"
		}
		now := time.Now()
		return control.Operation{ID: id, Method: "network.stop", State: "canceled", Started: now, Finished: &now, Error: control.Failure("canceled", "canceled")}, nil
	})
	b := testBackend(app, "network.stop", "operation.get")
	for _, args := range [][]string{{"stop"}, {"operation", "get", "original"}} {
		var stdout, stderr bytes.Buffer
		code := runWithBackend(t.Context(), append(args, "--json"), &stdout, &stderr, b)
		if code != 7 || !strings.Contains(stdout.String(), `"status":"canceled"`) ||
			!strings.Contains(stdout.String(), `"acceptance":"accepted"`) || stderr.Len() != 0 {
			t.Fatal(code, stdout.String(), stderr.String())
		}
	}
	o, err := parse([]string{"operation", "get", "original", "--agent-id=previous"})
	if err != nil {
		t.Fatal(err)
	}
	got := command(t.Context(), testBackend(agentclient.Application{AgentID: "current"}, "operation.get"), o)
	if got.Error == nil || got.Error.Code != "stale" || got.OperationID != "original" {
		t.Fatal(got)
	}
}

func TestCLIProjectsStatusData(t *testing.T) {
	app := testApplication("agent", func(control.Request) (any, *control.Error) {
		return json.RawMessage(`{"phase":"running","mode":"proxy","strategy":"weighted","sampled_at":"2026-01-01T00:00:00Z","sequence":"42","session_bytes":"19000000000000001","unexpected":"hidden"}`), nil
	})
	var stdout, stderr bytes.Buffer
	code := runWithBackend(t.Context(), []string{"status", "--json"}, &stdout, &stderr, testBackend(app, "status"))
	if code != 0 || !strings.Contains(stdout.String(), `"session_bytes":"19000000000000001"`) ||
		!strings.Contains(stdout.String(), `"agentID":"agent"`) ||
		strings.Contains(stdout.String(), "unexpected") || stderr.Len() != 0 {
		t.Fatal(code, stdout.String(), stderr.String())
	}
}

func TestSubmitDistinguishesUnsentAndAcceptedOperations(t *testing.T) {
	o, err := parse([]string{"stop", "--wait"})
	if err != nil {
		t.Fatal(err)
	}
	absent := agentclient.Application{AgentID: "agent", Client: agentclient.Client{Dial: func(context.Context) (net.Conn, error) {
		return nil, agentclient.ErrAgentAbsent
	}}}
	got := command(t.Context(), testBackend(absent, "network.stop"), o)
	if got.Error == nil || got.Error.Code != "offline" || got.OperationID != "" || got.Acceptance != "" {
		t.Fatal(got)
	}
	running := testApplication("agent", func(req control.Request) (any, *control.Error) {
		if req.Method == "operation.get" {
			return nil, control.Failure("busy", "wait slots full")
		}
		return control.Operation{ID: req.ID, Method: req.Method, State: "running", Started: time.Now()}, nil
	})
	got = command(t.Context(), testBackend(running, "network.stop", "operation.get"), o)
	if got.Status != "running" || got.OperationID == "" || got.Acceptance != "accepted" || exitCode(got.Error) != 6 {
		t.Fatal(got)
	}
	o.wait = false
	got = command(t.Context(), testBackend(running, "network.stop"), o)
	if got.Status != "running" || got.OperationID == "" || got.Acceptance != "accepted" || exitCode(got.Error) != 0 {
		t.Fatal(got)
	}
}
