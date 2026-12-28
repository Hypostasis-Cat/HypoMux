package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestCLIPinAllActionsAndRespectExplicitWait(t *testing.T) {
	for _, cmd := range []string{"start --wait", "stop", "diagnose --adapter link-a", "hotspot start --wait", "nat detect --adapter link-a", "scheduling set --strategy weighted --dry-run"} {
		o, err := parse(strings.Fields(cmd + " --agent-id=original"))
		if err != nil || o.agentID != "original" {
			t.Fatal(cmd, err)
		}
		if o.command.method == "sharing.start" && o.timeout != 4*time.Minute {
			t.Fatal("hotspot startup window too short")
		}
		b := testBackend(agentclient.Application{AgentID: "replacement"}, "hello")
		line := invokeJSON(t, b, cmd+" --agent-id original", 5)
		if !strings.Contains(line, `"code":"stale"`) || !strings.Contains(line, `"agentID":"original"`) {
			t.Fatal(line)
		}
	}
	o, err := parse(strings.Fields("hotspot start --wait --timeout 3s"))
	if err != nil || o.timeout != 3*time.Second {
		t.Fatal("ignored explicit timeout")
	}
	if _, err := parse(strings.Fields("diagnose --latest --agent-id x")); err == nil {
		t.Fatal("pin on read-only diagnostic")
	}
}

func TestCLISessionStopRequiresAdvertisedSupport(t *testing.T) {
	for _, cmd := range []string{"--session-id a", "stop --session-id=", "stop --session-id a --session-id b", "start --session-id a", "hotspot stop --session-id a", "status --session-id a"} {
		if _, err := parse(strings.Fields(cmd)); err == nil {
			t.Errorf("unexpected option accepted: %s", cmd)
		}
	}
	b := testBackend(agentclient.Application{AgentID: "one"}, "network.stop")
	cmd := "stop --session-id session-original --agent-id one"
	line := invokeJSON(t, b, cmd, 2)
	if !strings.Contains(line, `"code":"version"`) {
		t.Fatal(line)
	}
	if strings.Contains(strings.Join(capabilitiesFor(control.Hello{Methods: []string{"network.stop"}}).Commands, " "), "--session-id") {
		t.Fatal("advertised unsupported stop guard")
	}
	app := testApplication("one", func(r control.Request) (any, *control.Error) {
		if r.Method != "network.stop" || len(r.Params) != 1 || string(r.Params[0]) != `"session-original"` {
			t.Errorf("missing session guard: %v", r.Params)
		}
		return nil, control.Failure("stale", "session changed")
	})
	b.connect = func(context.Context) (agentclient.Application, control.Hello, error) {
		return app, control.Hello{Role: control.CLI, AgentID: "one", SessionStop: true, Methods: []string{"network.stop"}}, nil
	}
	invokeJSON(t, b, cmd, 5)
}

func TestCLINATTextPreservesPartialEvidence(t *testing.T) {
	seen := true
	n := natData{State: "inconclusive", Adapter: "link-anon", NATType: "inconclusive", Mapping: "address_port_dependent", Filtering: "inconclusive", MappingObserved: &seen, FirewallLimited: true, Attempts: []string{"host_firewall"}}
	s := n.text()
	for _, want := range []string{"地址和端口相关", "过滤行为 未确定", "已收到 STUN", "nat firewall"} {
		if !strings.Contains(s, want) {
			t.Fatal(s)
		}
	}
	n.FirewallLimited = false
	n.Attempts = []string{"timeout", "timeout", "unsupported"}
	if text := n.text(); strings.Count(text, "超时") != 1 || !strings.Contains(text, "不支持") {
		t.Fatal(text)
	}
}

func TestCLISeparatesGatewayReadinessFromVerifiedSharing(t *testing.T) {
	result := control.HotspotSummary{State: "running", Ready: true, GatewayReady: true, SharingCheck: "unobserved"}
	raw, _ := json.Marshal(result)
	h, err := decodeHotspot(raw, "sharing.start")
	if err != nil || !strings.Contains(h.text(), "本地网关就绪") || !strings.Contains(h.text(), "尚未验证") || !strings.Contains(h.text(), "ICS") {
		t.Fatal(h, err)
	}
	for _, bad := range []string{"unknown native detail", "verified"} {
		result.SharingCheck = bad
		raw, _ = json.Marshal(result)
		if _, err := decodeHotspot(raw, "sharing.start"); err == nil {
			t.Fatal("accepted inconsistent hotspot check", bad)
		}
	}
}

func TestCLINetworkReceiptsMatchRequestedState(t *testing.T) {
	for _, tc := range []struct {
		method, phase  string
		stale, cleanup bool
	}{
		{"network.start", "stopped", false, false}, {"network.stop", "running", false, false},
		{"network.start", "running", true, false}, {"network.stop", "stopped", false, true},
	} {
		raw, _ := json.Marshal(control.AutomationStatus{Mode: "proxy", Strategy: "weighted", SampledAt: time.Now(), Phase: tc.phase, Stale: tc.stale, CleanupPending: tc.cleanup})
		out := operationOutput(control.Operation{State: "succeeded", Method: tc.method, ID: "original", Result: raw}, "agent", options{})
		if out.Error == nil || out.Error.Code != "protocol" || out.Data != nil || out.OperationID != "original" {
			t.Fatal(out)
		}
	}
}

func TestCLIProbeRefusesPartialDuplicateAndUnrequestedLinks(t *testing.T) {
	for _, raw := range []string{
		`{"state":"idle","results":[]}`,
		`{"state":"running","total":2,"results":[]}`,
		`{"state":"completed","completed_at":"2026-12-01T00:00:00Z","total":2,"completed":2,"results":[{"id":"a","status":"available"},{"id":"a","status":"limited"}]}`,
		`{"state":"completed","completed_at":"2026-12-01T00:00:00Z","total":2,"completed":2,"results":[{"id":"a","status":"available"},{"id":"c","status":"limited"}]}`,
	} {
		app := testApplication("agent", func(control.Request) (any, *control.Error) { return json.RawMessage(raw), nil })
		if line := invokeJSON(t, testBackend(app, "diagnostics.probe"), "diagnose --adapter a --adapter b", 7); !strings.Contains(line, `"code":"protocol"`) {
			t.Fatal(line)
		}
	}
}

func TestCLISchedulingPreviewText(t *testing.T) {
	app := testApplication("agent", func(control.Request) (any, *control.Error) {
		return json.RawMessage(`{"strategy":"weighted","current":"round-robin","existing_connections":"none","requires_approval":true}`), nil
	})
	var out, stderr bytes.Buffer
	code := runWithBackend(t.Context(), strings.Fields("scheduling set --strategy weighted --dry-run"), &out, &stderr, testBackend(app, "scheduling.set"))
	if code != 0 || !strings.Contains(out.String(), "仅保存供下次启动") || stderr.Len() != 0 {
		t.Fatal(code, out.String(), stderr.String())
	}
}

func TestUtilityCommandsAreNarrow(t *testing.T) {
	for _, cmd := range []string{"nat detect", "nat detect --adapter a --adapter b", "nat detect --server sample",
		"nat detect --adapter a --dry-run", "nat detect --adapter a --wait", "nat status --adapter a", "nat firewall --wait",
		"nat allow", "wfp repair", "wfp status --yes", "hotspot status --wait", "hotspot start --password foo",
		"hotspot start --mode tun", "hotspot stop --strategy weighted", "hotspot start --wait --dry-run", "hotspot stop --yes",
		"hotspot stop different-session", "permissions --wait", "permissions grant", "permissions --agent-id a"} {
		if _, err := parse(strings.Fields(cmd)); err == nil {
			t.Errorf("accepted %s", cmd)
		}
	}
	if strings.Contains(usage("hotspot status"), "--wait") || !strings.Contains(usage("hotspot start"), "--wait") ||
		strings.Contains(usage("nat status"), "--adapter") || !strings.Contains(usage("nat detect"), "STUN") {
		t.Fatal("unscoped help")
	}
}

func TestCLIUtilityReadingsAndIncompleteReplies(t *testing.T) {
	for _, tc := range []struct{ cmd, method, body string }{
		{"hotspot status", "sharing.summary", `{"state":"running","ready":true,"sharing_verified":false,"clients":1,"cleanup_complete":false,"ssid":"hidden","devices":["hidden"]}`},
		{"nat status", "nat.summary", `{"state":"idle","attempts":[],"host_firewall_limited":false,"duration_ms":0,"server":"hidden"}`},
		{"nat detect --adapter link-a", "nat.probe", `{"state":"inconclusive","adapter":"link-a","duration_ms":100,"attempts":["host_firewall"],"host_firewall_limited":true,"started_at":"2026-12-01T00:00:00Z","completed_at":"2026-12-01T00:00:00.1Z","public_endpoint":"hidden"}`},
		{"nat firewall", "nat.firewall.summary", `{"supported":true,"enabled":true,"allowed":false,"detail":"hidden"}`},
		{"wfp status", "wfp.summary", `{"supported":true,"strict_route":true,"remembered_failure":false,"engine_available":true,"checked_at":"2026-12-01T00:00:00Z","detail":"hidden"}`},
	} {
		for _, bad := range []bool{false, true} {
			body, code := tc.body, 0
			if bad {
				body, code = "{}", 7
			}
			app := testApplication("agent", func(r control.Request) (any, *control.Error) {
				if r.Method != tc.method || r.AgentID != "agent" {
					t.Error(r)
				}
				if r.Method == "nat.probe" {
					if len(r.Params) != 1 || string(r.Params[0]) != `"link-a"` {
						t.Error("bad adapter", r)
					}
				} else if len(r.Params) != 0 {
					t.Error(r)
				}
				return json.RawMessage(body), nil
			})
			line := invokeJSON(t, testBackend(app, tc.method), tc.cmd, code)
			if strings.Contains(line, "hidden") {
				t.Fatal(line)
			}
		}
	}
}

func TestCLISharingPreviewSubmitAndRecovery(t *testing.T) {
	for _, action := range []string{"start", "stop"} {
		method := "sharing." + action
		cmd := "hotspot " + action
		running := control.HotspotSummary{State: "running", Ready: true, Clients: 3, SharingVerified: true}
		stopped := control.HotspotSummary{State: "stopped", Ready: true, CleanupComplete: true}
		before, after := stopped, running
		if action == "stop" {
			before, after = running, stopped
		}
		app := testApplication("current", func(r control.Request) (any, *control.Error) {
			if r.AgentID != "current" {
				t.Error(r)
			}
			if r.Method == "operation.get" {
				r.ID = "known"
			} else {
				if r.Method != method || len(r.Params) != 1 {
					t.Error(r)
					return nil, control.Failure("invalid", "test")
				}
				if string(r.Params[0]) == "true" {
					return control.HotspotPreview{Action: method, Current: before, RequiresApproval: true}, nil
				}
				if string(r.Params[0]) != "false" {
					t.Error("unexpected credentials", r)
				}
			}
			raw, _ := json.Marshal(after)
			now := time.Now().UTC()
			return control.Operation{ID: r.ID, Method: method, State: "succeeded", Started: now, Finished: &now, Result: raw}, nil
		})
		b := testBackend(app, method, "operation.get")
		invokeJSON(t, b, cmd+" --dry-run --agent-id old", 5)
		invokeJSON(t, b, cmd+" --dry-run", 0)
		invokeJSON(t, b, cmd+" --wait", 0)
		line := invokeJSON(t, b, "operation get known --wait --agent-id current", 0)
		if !strings.Contains(line, method) || !strings.Contains(line, after.State) {
			t.Fatal(line)
		}
		raw, _ := json.Marshal(before)
		if _, err := decodeHotspot(raw, method); err == nil {
			t.Fatal("accepted wrong final state")
		}
	}
}

func TestPermissionsDistinguishUnsupportedFromDisabled(t *testing.T) {
	b := backend{connect: func(context.Context) (agentclient.Application, control.Hello, error) {
		return agentclient.Application{AgentID: "one"}, control.Hello{Role: control.CLI, AgentID: "one", Methods: []string{"hello", "network.start"}, DisabledMethods: []string{"sharing.start", "nat.probe"}}, nil
	}}
	result := invokeJSON(t, b, "permissions", 0)
	for _, value := range []string{"approval_required", "disabled", "unavailable"} {
		if !strings.Contains(result, value) {
			t.Fatal(result)
		}
	}
	invokeJSON(t, b, "hotspot start --wait", 4)
	invokeJSON(t, b, "nat detect --adapter link-a", 4)
	invokeJSON(t, b, "hotspot stop", 2)
}

func TestNATResultsRejectUnexpectedCodesAndOtherAdapters(t *testing.T) {
	for _, mode := range []string{"other-adapter", "attempt-detail", "mapping-detail"} {
		app := testApplication("agent", func(control.Request) (any, *control.Error) {
			now := time.Now()
			data := control.NATSummary{State: "completed", Adapter: "link-a", NATType: "full_cone", StartedAt: now, CompletedAt: now, Attempts: []string{"success"}}
			switch mode {
			case "other-adapter":
				data.Adapter = "link-b"
			case "attempt-detail":
				data.Attempts = []string{"private-detail"}
			case "mapping-detail":
				data.Mapping = "private-detail"
			}
			return data, nil
		})
		line := invokeJSON(t, testBackend(app, "nat.probe"), "nat detect --adapter link-a", 7)
		if strings.Contains(line, "private-detail") {
			t.Fatal(line)
		}
	}
}
