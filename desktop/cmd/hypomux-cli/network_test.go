package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestNetworkEditArguments(t *testing.T) {
	for _, tc := range []struct {
		cmd  string
		edit control.NetworkEdit
	}{
		{"mode set tun", control.NetworkEdit{Mode: "tun"}},
		{"adapters select a b", control.NetworkEdit{Adapters: []string{"a", "b"}}},
		{"adapters weight a 100", control.NetworkEdit{Weights: map[string]int{"a": 100}}},
		{"scheduling set --strategy weighted --weight a=1 --weight=b=9", control.NetworkEdit{Strategy: "weighted", Weights: map[string]int{"a": 1, "b": 9}}},
		{"configure --mode proxy --adapters b a --weight b=7 --strategy weighted", control.NetworkEdit{Mode: "proxy", Adapters: []string{"b", "a"}, Weights: map[string]int{"b": 7}, Strategy: "weighted"}},
	} {
		for _, flag := range []string{"--dry-run", "--wait"} {
			o, err := parse(strings.Fields(tc.cmd + " " + flag + " --agent-id current"))
			if err != nil || !reflect.DeepEqual(o.edit, tc.edit) || o.command.method != "network.configure" || o.mutation() != (flag == "--wait") {
				t.Error(tc.cmd, err, o)
			}
		}
	}
	for _, cmd := range []string{"mode set auto", "mode set tun --strategy weighted", "configure", "configure --mode auto", "configure --adapters a a",
		"adapters weight a 0", "adapters weight a 101", "adapters weight a 1.5", "adapters select", "adapters select a --mode tun",
		"configure --weight a=2 --weight a=7", "configure --adapters a --weight b=9", "configure --mode proxy --dry-run --wait",
		"operation current id", "gateway status --weight a=1", "steam status --wait", "rules list --dry-run", "config show --mode tun",
		"adapters select a --yes", "scheduling set --strategy weighted --weight =2", "configure --mode tun --agent-id=",
	} {
		if _, err := parse(strings.Fields(cmd)); err == nil {
			t.Error("accepted", cmd)
		}
	}
}

func sampleChange() control.NetworkChange {
	return control.NetworkChange{
		Before: control.NetworkPlan{Mode: "proxy", Strategy: "weighted", Adapters: []control.NetworkMember{{ID: "a", Weight: 1}}},
		After:  control.NetworkPlan{Mode: "proxy", Strategy: "weighted", Adapters: []control.NetworkMember{{ID: "a", Weight: 4}}},
		State:  "preview", RequiresApproval: true, ExistingConnections: "none",
	}
}

func TestCLIValidatesNetworkEditsAndLatestReceipt(t *testing.T) {
	var calls int
	app := testApplication("current", func(r control.Request) (any, *control.Error) {
		calls++
		change := sampleChange()
		switch r.Method {
		case "network.configure":
			if r.AgentID != "current" || len(r.Params) != 2 || string(r.Params[0]) != `{"weights":{"a":4}}` {
				t.Error(r)
			}
			if string(r.Params[1]) == "true" {
				return change, nil
			}
		case "operation.current":
			return control.LatestOperation{ID: "own-job"}, nil
		case "operation.get":
			if string(r.Params[0]) != `"own-job"` || string(r.Params[1]) != "true" {
				t.Error(r)
			}
			r.ID = "own-job"
		default:
			t.Error("unexpected method", r.Method)
		}
		now := time.Now()
		change.State = "saved"
		raw, _ := json.Marshal(change)
		return control.Operation{ID: r.ID, Method: "network.configure", Started: now, Finished: &now, State: "succeeded", Result: raw}, nil
	})
	b := testBackend(app, "network.configure", "operation.current", "operation.get")
	invokeJSON(t, b, "adapters weight a 4 --agent-id old", 5)
	if calls != 0 {
		t.Fatal("sent change to wrong instance")
	}
	for _, cmd := range []string{"adapters weight a 4 --dry-run", "adapters weight a 4 --wait", "operation current --wait"} {
		raw := invokeJSON(t, b, cmd, 0)
		if !strings.Contains(raw, `"weight":4`) || strings.HasPrefix(cmd, "operation") && !strings.Contains(raw, `"operationID":"own-job"`) {
			t.Fatal(raw)
		}
	}
	wrong := testApplication("current", func(r control.Request) (any, *control.Error) { return sampleChange(), nil })
	invokeJSON(t, testBackend(wrong, "network.configure"), "adapters weight a 8 --dry-run", 7)
	invokeJSON(t, testBackend(wrong, "network.configure"), "mode set proxy --dry-run", 7)
	invokeJSON(t, testBackend(wrong, "network.configure"), "adapters select a --dry-run", 7)
	invokeJSON(t, testBackend(wrong, "scheduling.set"), "adapters weight a 8 --dry-run", 2)
}

func TestCLISummaryProjectionAndMissingFields(t *testing.T) {
	for _, tc := range []struct{ cmd, method, raw string }{
		{"gateway status", "gateway.status", `{"state":"inactive","rate_unit":"bit/s","alternate_in_use":false,"paths":[],"private":"hidden"}`},
		{"steam status", "steam.summary", `{"state":"disabled","available":true,"configured":false,"enabled":false,"recognized":0,"effective_replacements":0,"transfer_failures":0,"fallbacks":0,"switched_bytes":"0","original_bytes":"0","entries":["hidden"]}`},
		{"rules list", "rules.summary", `{"state":"saved","enabled":1,"total":2,"ip":0,"domain":1,"process":0,"subscriptions":0,"enabled_subscriptions":0,"pending_downloads":0,"value":"hidden"}`},
		{"config show", "network.settings", `{"state":"saved","saved":{"mode":"tun","strategy":"weighted","adapters":[],"dns_server":"hidden"}}`},
		{"operation current", "operation.current", `{"operation_id":"","private":"hidden"}`},
	} {
		for _, bad := range []bool{false, true} {
			code := 0
			body := tc.raw
			if bad {
				code = 7
				body = "{}"
			}
			app := testApplication("agent", func(r control.Request) (any, *control.Error) {
				if r.Method != tc.method || len(r.Params) != 0 {
					t.Error(r)
				}
				return json.RawMessage(body), nil
			})
			line := invokeJSON(t, testBackend(app, tc.method, "operation.get"), tc.cmd, code)
			if strings.Contains(line, "hidden") {
				t.Error(line)
			}
		}
	}
	g := gatewayData{State: "observed", Paths: []control.GatewayLink{{ID: "a", State: "active", Down: 8000000, RTT: 3.5}}}
	if !strings.Contains(g.text(), "8.000 Mbit/s") || !strings.Contains(g.text(), "3.5 ms") {
		t.Fatal(g.text())
	}
}
