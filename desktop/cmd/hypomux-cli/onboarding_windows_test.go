//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agent"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/controlapi"
)

func TestCLIFreshAgentProcess(t *testing.T) {
	if dir := os.Getenv("HYPOMUX_CLI_E2E_HOST"); dir != "" {
		runCLIOnboardingHost(t, dir)
		return
	}
	installed := os.Getenv("HYPOMUX_CLI_E2E_EXE")
	if installed == "" {
		t.Skip("set HYPOMUX_CLI_E2E_EXE to a freshly built hypomux-cli.exe")
	}
	root := t.TempDir()
	cli := filepath.Join(root, "hypomux-cli.exe")
	copyOnboardingExecutable(t, installed, cli)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	run := func(want int, args ...string) output {
		t.Helper()
		cmd := exec.CommandContext(ctx, cli, args...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		var res output
		decodeErr := json.Unmarshal(stdout.Bytes(), &res)
		if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != want || decodeErr != nil ||
			res.Schema != 1 || res.ExitCode != want || stderr.Len() != 0 {
			t.Fatalf("%v: %v; stdout=%q stderr=%q decode=%v", args, err, &stdout, &stderr, decodeErr)
		}
		return res
	}
	data := func(res output) map[string]any {
		t.Helper()
		v, ok := res.Data.(map[string]any)
		if !ok {
			t.Fatalf("expected object, got %+v", res)
		}
		return v
	}
	if version := data(run(0, "version", "--json"))["version"]; version == "" || version == nil {
		t.Fatal("missing CLI version")
	}
	listed := map[string][]string{}
	for _, item := range data(run(0, "commands", "--json"))["commands"].([]any) {
		entry := item.(map[string]any)
		name := entry["command"].(string)
		for _, arg := range entry["argv"].([]any) {
			listed[name] = append(listed[name], arg.(string))
		}
	}
	args := func(name string, options ...string) []string {
		t.Helper()
		if len(listed[name]) == 0 {
			t.Fatalf("command %q missing from catalog", name)
		}
		return slices.Concat(listed[name], []string{"--json"}, options)
	}
	if skill := data(run(0, args("skill")...)); skill["name"] != "hypomux" || skill["markdown"] != skillMarkdown {
		t.Fatal("exported skill does not match the CLI sources")
	}
	// Claim the real session pipe only if empty. A running installation keeps ownership.
	offline := exec.CommandContext(ctx, cli, args("capabilities", "--timeout=1s")...)
	if err := offline.Run(); offline.ProcessState == nil || offline.ProcessState.ExitCode() != 3 {
		t.Fatalf("requires the current Windows user's Agent pipe to be idle: %v", err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	hostExe := filepath.Join(root, "hypomux.exe")
	copyOnboardingExecutable(t, self, hostExe)
	host := exec.CommandContext(ctx, hostExe, "-test.run=^TestCLIFreshAgentProcess$")
	host.Env = append(os.Environ(), "HYPOMUX_CLI_E2E_HOST="+root)
	input, err := host.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	host.Stdout, host.Stderr = os.Stdout, os.Stderr
	if err := host.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = input.Close()
		if err := host.Wait(); err != nil {
			t.Error(err)
		}
	}()
	waitForOnboardingFile(t, ctx, filepath.Join(root, "ready"))
	capabilities := run(0, args("capabilities")...)
	available := data(capabilities)["availableCommands"].([]any)
	if capabilities.AgentID == "" || !slices.Contains(available, any("scheduling set")) || !slices.Contains(available, any("operation get")) {
		t.Fatalf("missing automation capability: %+v", capabilities)
	}
	state := func() map[string]any {
		t.Helper()
		res := run(0, args("status")...)
		if res.AgentID != capabilities.AgentID || data(res)["phase"] != "stopped" {
			t.Fatalf("unexpected isolated Agent status: %+v", res)
		}
		return data(res)
	}
	oldStrategy, ok := state()["strategy"].(string)
	if !ok || oldStrategy == "" {
		t.Fatal("missing current strategy")
	}
	for _, name := range []string{"adapters list", "traffic watch"} {
		var flags []string
		if name == "traffic watch" {
			flags = []string{"--count=1", "--duration=4s"}
		}
		if res := run(0, args(name, flags...)...); res.AgentID != capabilities.AgentID || res.Data == nil {
			t.Fatalf("%s: %+v", name, res)
		}
	}
	summaryResult := run(0, args("traffic summary", "--count=2", "--duration=4s")...)
	summary := data(summaryResult)
	if summaryResult.AgentID != capabilities.AgentID || summary["phase"] != "stopped" || summary["snapshots"] != 1.0 || summary["valid_samples"] != 0.0 {
		t.Fatalf("unexpected idle summary: %+v", summaryResult)
	}
	newStrategy := "latency-first"
	if oldStrategy == newStrategy {
		newStrategy = "weighted"
	}
	preview := data(run(0, args("scheduling set", "--strategy="+newStrategy, "--dry-run")...))
	if preview["current"] != oldStrategy || preview["strategy"] != newStrategy || preview["requires_approval"] != true || state()["strategy"] != oldStrategy {
		t.Fatalf("unexpected scheduling preview: %+v", preview)
	}
	t.Logf("discovered %d commands, read stopped state, adapters and a traffic sample, previewed %v → %s", len(listed), oldStrategy, newStrategy)

	type receipt struct{ AgentID, OperationID string }
	persist := func() receipt {
		t.Helper()
		r := receipt{capabilities.AgentID, control.NewID()}
		body, _ := json.Marshal(r)
		if err := os.WriteFile(filepath.Join(root, "receipt.json"), body, 0600); err != nil {
			t.Fatal(err)
		}
		return r
	}
	writeArgs := func(r receipt, strategy string, more ...string) []string {
		return args("scheduling set", slices.Concat([]string{"--strategy=" + strategy, "--agent-id=" + r.AgentID, "--operation-id=" + r.OperationID}, more)...)
	}
	verifyChange := func(r receipt, strategy string, argv []string) {
		t.Helper()
		res := run(0, argv...)
		if res.Status != "succeeded" || res.Acceptance != "accepted" || res.AgentID != r.AgentID || res.OperationID != r.OperationID ||
			data(res)["strategy"] != strategy || state()["strategy"] != strategy {
			t.Fatalf("operation did not reconcile: %+v", res)
		}
	}
	r := persist()
	write := exec.CommandContext(ctx, cli, writeArgs(r, newStrategy)...)
	var stdout bytes.Buffer
	write.Stdout = &stdout
	if err := write.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if write.ProcessState == nil {
			_ = write.Process.Kill()
			_ = write.Wait()
		}
	}()
	waitForOnboardingFile(t, ctx, filepath.Join(root, "accepted"))
	if err := write.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := write.Wait(); err == nil || stdout.Len() != 0 {
		t.Fatalf("expected termination before the write receipt: err=%v stdout=%q", err, &stdout)
	}
	saved, err := os.ReadFile(filepath.Join(root, "receipt.json"))
	var recovered receipt
	if err != nil || json.Unmarshal(saved, &recovered) != nil {
		t.Fatalf("could not recover persisted receipt: %v", err)
	}
	verifyChange(recovered, newStrategy, args("operation get", recovered.OperationID, "--agent-id="+recovered.AgentID, "--wait"))
	t.Log("killed the writer after backend acceptance and recovered success from persisted IDs")

	r = persist()
	res := run(6, writeArgs(r, oldStrategy, "--timeout=3s")...)
	if res.Next == nil || res.Next.Action != "query-operation" || res.OperationID != r.OperationID || res.Acceptance != "unknown" {
		t.Fatalf("unexpected lost receipt: %+v", res)
	}
	verifyChange(r, oldStrategy, append(res.Next.Argv, "--wait", "--timeout=5s"))
	t.Log("recovered a timed-out write using returned argv with a caller-specific wait budget")
}

func copyOnboardingExecutable(t *testing.T, source, destination string) {
	t.Helper()
	body, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, body, 0700); err != nil {
		t.Fatal(err)
	}
}

func waitForOnboardingFile(t *testing.T, ctx context.Context, path string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		if _, err := os.Stat(path); err == nil {
			return
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		pause(ctx, 20*time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", filepath.Base(path))
}

type onboardingHost struct {
	*agent.Agent
	dir string
}

func (a onboardingHost) Handle(ctx context.Context, peer control.Peer, req control.Request) control.Response {
	switch req.Method {
	case "hello", "status", "links", "status.wait", "traffic", "traffic.wait", "operation.get", "scheduling.set":
	default:
		return control.Response{Version: control.Version, ID: req.ID, AgentID: a.State().AgentID,
			Error: control.Failure("forbidden", "outside onboarding fixture")}
	}
	res := a.Agent.Handle(ctx, peer, req)
	if req.Method == "scheduling.set" && len(req.Params) == 2 && string(req.Params[1]) == "false" && res.Error == nil {
		// Hold the acknowledgement after the real route commits the operation.
		if err := os.WriteFile(filepath.Join(a.dir, "accepted"), nil, 0600); err != nil {
			return control.Response{Version: res.Version, ID: res.ID, AgentID: res.AgentID, Error: control.Failure("execution", err.Error())}
		}
		<-ctx.Done()
	}
	return res
}

func runCLIOnboardingHost(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HYPOMUX_DATA_DIR", filepath.Join(dir, "profile"))
	listener, err := controlapi.Listen()
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	a, err := agent.New(agent.Host{Approve: func(context.Context, string) bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
	if err := os.WriteFile(filepath.Join(dir, "ready"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := (controlapi.Server{Listener: listener, Handler: onboardingHost{a, dir}, Identify: controlapi.Identify}).Serve(ctx); err != nil {
		t.Fatalf("serve isolated Agent: %v", err)
	}
}
