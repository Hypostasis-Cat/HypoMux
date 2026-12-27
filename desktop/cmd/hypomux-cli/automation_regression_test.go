package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/session"
)

func TestWatchDurationWithUndrainedStdout(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	defer r.Close()

	var count atomic.Int64
	app := testApplication("agent", func(control.Request) (any, *control.Error) {
		return json.RawMessage(fmt.Sprintf("{\"sequence\":\"%d\"}", count.Add(1))), nil
	})
	b := testBackend(app, "status", "status.wait")
	done := make(chan int, 1)
	start := time.Now()
	go func() {
		args := []string{"traffic", "watch", "--json", "--duration=200ms"}
		done <- runWithBackend(t.Context(), args, w, io.Discard, b)
	}()
	// A parent can wait for exit before draining its redirected output.
	// Leave ample time for scheduling beyond the 200ms watch budget.
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("watch ended with exit code %d", code)
		}
	case <-time.After(1200 * time.Millisecond):
		blocked := count.Load()
		go func() { _, _ = io.Copy(io.Discard, r) }()
		select {
		case code := <-done:
			t.Errorf("200ms watch still blocked at 1.2s after %d samples. Draining stdout released it after %s with exit code %d", blocked, time.Since(start), code)
		case <-time.After(time.Second):
			t.Fatal("watch did not exit even after draining stdout")
		}
	}
}

func TestWatchWithInheritedUndrainedStdout(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the installed CLI uses Windows pipes")
	}
	const child = "HYPOMUX_TEST_UNDRAINED_STDOUT"
	if os.Getenv(child) == "1" {
		app := testApplication("agent", func(control.Request) (any, *control.Error) {
			// One sample exceeds the anonymous pipe buffer and cannot be fully written.
			return map[string]string{"sequence": "1", "phase": strings.Repeat("a", 128<<10)}, nil
		})
		args := []string{"traffic", "watch", "--json", "--duration=500ms"}
		os.Exit(runWithBackend(t.Context(), args, os.Stdout, os.Stderr, testBackend(app, "status", "status.wait")))
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	process := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWatchWithInheritedUndrainedStdout$")
	process.Env = append(os.Environ(), child+"=1")
	var stderr bytes.Buffer
	process.Stdout, process.Stderr = w, &stderr
	if err := process.Run(); err != nil {
		t.Fatalf("watch with undrained inherited stdout: %v, %v, stderr=%q", err, ctx.Err(), &stderr)
	}
}

func TestLostConflictDoesNotConfirmDifferentStrategy(t *testing.T) {
	t.Run("immediate lookup", func(t *testing.T) { checkLostConflict(t, false) })
	t.Run("retry via next.argv after busy pipe", func(t *testing.T) { checkLostConflict(t, true) })
}

func checkLostConflict(t *testing.T, delayLookup bool) {
	t.Helper()
	const id = "task_1"
	m := session.New(nil)
	first, err := control.NewRequest("scheduling.set", "weighted", false)
	if err != nil {
		t.Fatal(err)
	}
	first.ID = id
	_, err = m.Submit(control.CLI, first, func(context.Context) (any, error) {
		return map[string]string{"strategy": "weighted"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	prior, err := m.Get(ctx, control.CLI, id, true)
	if err != nil || prior.State != "succeeded" {
		t.Fatal(prior, err)
	}

	// Reuse the actual operation store. Drop only the conflict response.
	// The follow-up lookup returns the earlier completed operation.
	var conflict atomic.Bool
	var dials atomic.Int32
	client := agentclient.Client{Dial: func(ctx context.Context) (net.Conn, error) {
		if dial := dials.Add(1); delayLookup && (dial == 2 || dial == 3) {
			return nil, control.Failure("busy", "pipe busy")
		}
		c, s := net.Pipe()
		go func() {
			defer s.Close()
			var r control.Request
			if err := control.ReadMessage(s, &r); err != nil {
				t.Error(err)
				return
			}
			switch r.Method {
			case "scheduling.set":
				_, _, err := m.Lookup(control.CLI, r)
				if e, ok := err.(*control.Error); ok && e.Code == "conflict" {
					conflict.Store(true)
				}
				return
			case "operation.get":
				if len(r.Params) != 2 || string(r.Params[0]) != `"task_1"` {
					t.Errorf("unexpected query %+v", r)
					return
				}
				op, err := m.Get(ctx, control.CLI, id, false)
				if err != nil {
					t.Error(err)
					return
				}
				result, err := json.Marshal(op)
				if err != nil {
					t.Error(err)
					return
				}
				_ = control.WriteMessage(s, control.Response{Version: control.Version, ID: r.ID, AgentID: "agent", Result: result})
			default:
				t.Errorf("unexpected method %s", r.Method)
			}
		}()
		return c, nil
	}}
	b := testBackend(agentclient.Application{AgentID: "agent", Client: client}, "scheduling.set", "operation.get")
	var stdout bytes.Buffer
	args := []string{"scheduling", "set", "--strategy=latency-first", "--operation-id=" + id, "--agent-id=agent", "--json"}
	code := runWithBackend(ctx, args, &stdout, io.Discard, b)
	if !conflict.Load() {
		t.Fatal("setup failed to trigger a conflict")
	}
	var res output
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if delayLookup {
		for range 2 {
			if code != 6 || res.Status != "unknown" || res.Acceptance != "unknown" || res.Next == nil ||
				res.Next.Action != "query-operation" || !slices.Contains(res.Next.Argv, "--expected-strategy=latency-first") {
				t.Fatalf("expected pending reply with pinned recovery parameters, got %s", &stdout)
			}
			args := res.Next.Argv
			stdout.Reset()
			code = runWithBackend(ctx, args, &stdout, io.Discard, b)
			res = output{}
			if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
		}
	}
	if code != 5 || res.Status != "failed" || res.Acceptance != "" || res.Error == nil || res.Error.Code != "conflict" {
		t.Errorf("conflicting latency-first write returned %d: %s", code, stdout.String())
	}
}

func TestLostSchedulingReceiptRequiresMatchingStrategy(t *testing.T) {
	for _, tc := range []struct {
		name, state, status, acceptance string
		result                          json.RawMessage
		code                            int
	}{
		{"matched", "succeeded", "succeeded", "accepted", json.RawMessage(`{"strategy":"weighted"}`), 0},
		{"missing strategy", "succeeded", "unknown", "unknown", json.RawMessage(`{}`), 6},
		{"still running", "running", "unknown", "unknown", nil, 6},
		{"failed", "failed", "unknown", "unknown", nil, 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes atomic.Int32
			app := testApplication("agent", func(req control.Request) (any, *control.Error) {
				if req.Method == "scheduling.set" {
					writes.Add(1)
					return nil, nil // No usable submission receipt.
				}
				if req.Method != "operation.get" || len(req.Params) != 2 || string(req.Params[0]) != `"task_1"` {
					t.Errorf("unexpected request %+v", req)
					return nil, control.Failure("invalid", "unexpected request")
				}
				now := time.Now()
				op := control.Operation{ID: "task_1", Method: "scheduling.set", State: tc.state, Started: now, Result: tc.result}
				if tc.state != "running" {
					op.Finished = &now
				}
				if tc.state == "failed" {
					op.Error = control.Failure("execution", "test failure")
				}
				return op, nil
			})
			b := testBackend(app, "scheduling.set", "operation.get")
			commands := [][]string{
				{"scheduling", "set", "--strategy=weighted", "--operation-id=task_1", "--agent-id=agent", "--json"},
				{"operation", "get", "task_1", "--agent-id=agent", "--expected-strategy=weighted", "--json"},
			}
			for _, args := range commands {
				var stdout bytes.Buffer
				code := runWithBackend(t.Context(), args, &stdout, io.Discard, b)
				var res output
				if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
					t.Fatal(err)
				}
				if code != tc.code || res.Status != tc.status || res.Acceptance != tc.acceptance || res.OperationID != "task_1" || writes.Load() != 1 {
					t.Fatalf("%q: unexpected receipt (exit %d, %d writes): %s", args, code, writes.Load(), &stdout)
				}
				if code == 6 && (res.Next == nil || !slices.Contains(res.Next.Argv, "--expected-strategy=weighted")) {
					t.Fatalf("%q: pending receipt lost expected strategy: %s", args, &stdout)
				}
			}
		})
	}
}
