package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestMalformedDataCannotSignalSuccess(t *testing.T) {
	for _, tc := range []struct{ cmd, method, reply string }{
		{"status", "status", "{}"},
		{"status", "status", `{"phase":"","mode":"proxy","sampled_at":"2026-01-01T00:00:00Z"}`},
		{"status", "status", `{"phase":"running","mode":"tun","sampled_at":"0001-01-01T00:00:00Z"}`},
		{"scheduling set --strategy weighted --dry-run", "scheduling.set", "{}"},
		{"scheduling set --strategy weighted --dry-run", "scheduling.set", `{"strategy":"weighted","current":"round-robin","existing_connections":"retained"}`},
		{"scheduling set --strategy weighted --dry-run", "scheduling.set", `{"strategy":"weighted","current":"round-robin","existing_connections":"retained","requires_approval":null}`},
		{"scheduling set --strategy weighted --dry-run", "scheduling.set", `{"strategy":"latency-first","current":"round-robin","existing_connections":"retained","requires_approval":true}`},
		{"operation get job", "operation.get", `{"phase":23}`},
		{"operation get job", "operation.get", "{}"},
	} {
		app := testApplication("agent", func(control.Request) (any, *control.Error) {
			raw := json.RawMessage(tc.reply)
			if tc.method == "operation.get" {
				now := time.Now()
				return control.Operation{ID: "job", Method: "network.start", State: "succeeded", Started: now, Finished: &now, Result: raw}, nil
			}
			return raw, nil
		})
		var w, e bytes.Buffer
		code := runWithBackend(t.Context(), strings.Fields(tc.cmd+" --json"), &w, &e, testBackend(app, tc.method))
		var out output
		if json.Unmarshal(w.Bytes(), &out) != nil || code != 7 || out.Status != "failed" || out.Error == nil || out.Error.Code != "protocol" || out.Data != nil || e.Len() != 0 {
			t.Errorf("%s %s => %d %s", tc.cmd, tc.reply, code, w.String())
		}
		if tc.method == "operation.get" && (out.AgentID != "agent" || out.OperationID != "job" || out.Acceptance != "accepted") {
			t.Error("lost receipt", w.String())
		}
	}
}

func TestMismatchedCommittedStrategyRetainsReceipt(t *testing.T) {
	app := testApplication("instance", func(r control.Request) (any, *control.Error) {
		now := time.Now()
		return control.Operation{ID: r.ID, Method: r.Method, State: "succeeded", Started: now, Finished: &now,
			Result: json.RawMessage(`{"strategy":"round-robin"}`)}, nil
	})
	line := invokeJSON(t, testBackend(app, "scheduling.set"), "scheduling set --strategy weighted --wait", 7)
	var out output
	if json.Unmarshal([]byte(line), &out) != nil || out.Status != "failed" || out.Error == nil || out.Error.Code != "protocol" ||
		out.OperationID == "" || out.Method != "scheduling.set" || out.StartedAt.IsZero() || out.FinishedAt == nil || out.Data != nil {
		t.Fatal(line)
	}
}

func TestPreviewDistinguishesExplicitFalse(t *testing.T) {
	app := testApplication("agent", func(control.Request) (any, *control.Error) {
		return json.RawMessage(`{"strategy":"weighted","current":"round-robin","existing_connections":"retained","requires_approval":false}`), nil
	})
	var w, e bytes.Buffer
	if code := runWithBackend(t.Context(), strings.Fields("scheduling set --strategy weighted --dry-run --json"), &w, &e, testBackend(app, "scheduling.set")); code != 0 || !strings.Contains(w.String(), `"requires_approval":false`) {
		t.Fatal(code, w.String())
	}
}
