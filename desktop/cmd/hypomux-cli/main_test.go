package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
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
	} {
		o, err := parse(strings.Fields(cmd))
		if err != nil || o.command.method != want {
			t.Fatal(cmd, o, err)
		}
		if o.dry && o.mutation() {
			t.Fatal("dry run accepted as task")
		}
	}
	for _, bad := range []string{"start --yes", "stop --dry-run", "agent quit", "start --timeout -1s", "start --mode tun", "scheduling set", "config.get", "status --strategy=", "status --timeout 1s --timeout 2s", "status --agent-id old"} {
		if _, err := parse(strings.Fields(bad)); err == nil {
			t.Fatal("unsupported command accepted", bad)
		}
	}
	if _, err := parse([]string{"agent start"}); err == nil {
		t.Fatal("one argument parsed as a two-word command")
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

func TestCommandOptionsRequireSubcommand(t *testing.T) {
	for _, option := range []string{"--wait", "--dry-run", "--strategy=weighted", "--agent-id=agent"} {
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
		return json.RawMessage(`{"phase":"running","sequence":"42","session_bytes":"19000000000000001","unexpected":"hidden"}`), nil
	})
	var stdout, stderr bytes.Buffer
	code := runWithBackend(t.Context(), []string{"status", "--json"}, &stdout, &stderr, testBackend(app, "status"))
	if code != 0 || !strings.Contains(stdout.String(), `"session_bytes":"19000000000000001"`) ||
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
