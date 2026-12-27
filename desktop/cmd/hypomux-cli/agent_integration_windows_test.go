//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agent"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestCLIUsesCurrentAgentAndHonorsItsAuthorization(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	var approvals atomic.Int32
	a, err := agent.New(agent.Host{Approve: func(context.Context, string) bool {
		approvals.Add(1)
		return false
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	// Exercise the real Agent routes without taking over the user's named pipe.
	client := agentclient.Client{Dial: func(ctx context.Context) (net.Conn, error) {
		conn, server := net.Pipe()
		go func() {
			defer server.Close()
			var req control.Request
			if control.ReadMessage(server, &req) == nil {
				reply := a.Handle(ctx, control.Peer{Role: control.CLI}, req)
				_ = control.WriteMessage(server, reply)
			}
		}()
		return conn, nil
	}}
	b := backend{connect: func(ctx context.Context) (agentclient.Application, control.Hello, error) {
		return agentclient.Connect(ctx, client)
	}}
	runJSON := func(command string, wantCode int) output {
		t.Helper()
		var stdout, stderr bytes.Buffer
		code := runWithBackend(t.Context(), append(strings.Fields(command), "--json"), &stdout, &stderr, b)
		var result output
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Schema != 1 ||
			code != wantCode || stderr.Len() != 0 {
			t.Fatalf("%s: exit=%d stdout=%s stderr=%s decode=%v", command, code, stdout.String(), stderr.String(), err)
		}
		return result
	}
	_, hello, err := agentclient.Connect(t.Context(), client)
	if err != nil || hello.AgentID == "" {
		t.Fatal(hello, err)
	}
	before := a.Settings.Current().Strategy
	for _, command := range []string{"status", "adapters list", "scheduling set --strategy latency-first --dry-run"} {
		result := runJSON(command, 0)
		if result.Status != "ok" || result.AgentID != hello.AgentID || result.Data == nil {
			t.Fatalf("%s: %+v", command, result)
		}
	}
	if a.Settings.Current().Strategy != before {
		t.Fatal("dry run changed the stored strategy")
	}
	if r := runJSON("stop --agent-id=old --operation-id=request-a", 5); r.Error.Code != "stale" || approvals.Load() != 0 {
		t.Fatalf("request for a different instance: %+v", r)
	}
	if r := runJSON("stop --agent-id="+hello.AgentID+" --operation-id=request-a", 4); r.Error.Code != "denied" ||
		r.Acceptance != "" || approvals.Load() != 1 || r.Next == nil || r.Next.Action != "check-local-access" {
		t.Fatalf("request without approval: %+v", r)
	}
	if r := runJSON("operation get request-a --agent-id="+hello.AgentID, 5); r.Error.Code != "unknown" || r.Next == nil || r.Next.Action != "read-status" {
		t.Fatalf("lookup of denied request: %+v", r)
	}
	if _, err := a.Settings.UpdateFields(config.Settings{DisableExternalControl: true}, []string{"disable_external_control"}); err != nil {
		t.Fatal(err)
	}
	if result := runJSON("status", 4); result.Error == nil || result.Error.Code != "forbidden" {
		t.Fatalf("revoked access: %+v", result)
	}
	runJSON("commands", 0)
}
