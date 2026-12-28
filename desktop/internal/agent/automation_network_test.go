package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestNetworkEditRejectsUnknownAndAmbiguousFields(t *testing.T) {
	for _, raw := range []string{
		"null", "{}", `{"mode":"tun","mode":"proxy"}`, `{"Mode":"proxy"}`, `{"mode":null}`,
		`{"allow":true}`, `{"mode":"tun","system_proxy_takeover":true}`, `{"strategy":"bad"}`,
		`{"adapters":[]}`, `{"adapters":["a","a"]}`, `{"adapters":[null]}`, `{"weights":{}}`,
		`{"weights":{"a":1,"a":3}}`, `{"weights":{"a":null}}`, `{"weights":{"a":101}}`,
	} {
		if _, err := parseNetworkEdit(json.RawMessage(raw)); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func TestNetworkPreviewConsentAndAuthorization(t *testing.T) {
	var prompts int
	var a *Agent
	a = testAgent(t, func(_ context.Context, message string) bool {
		prompts++
		if !strings.Contains(message, "backup") || !strings.Contains(message, "× 3") || !strings.Contains(message, "weighted") {
			t.Error("incomplete local confirmation", message)
		}
		if prompts == 1 {
			return false
		}
		if _, err := a.Settings.UpdateFields(config.Settings{HTTPPort: 29999}, []string{"http_port"}); err != nil {
			t.Fatal(err)
		}
		return true
	})
	rows := []services.AdapterView{
		{ID: "private-1", Name: "primary", Address: "192.0.2.1", Operational: true},
		{ID: "private-2", Name: "backup", Address: "192.0.2.2", Operational: true},
		{ID: "private-3", Name: "forbidden", Address: "192.0.2.3", Operational: true},
		{ID: "private-4", Name: "offline", Operational: false},
	}
	if _, err := a.Settings.UpdateHomeStrategy("proxy", false, []string{"private-1", "private-4"}, nil, "round-robin"); err != nil {
		t.Fatal(err)
	}
	if err := a.Settings.SetEgressAllowed("private-2", true, rows); err != nil {
		t.Fatal(err)
	}
	a.approvalInventory = func() ([]services.AdapterView, error) { return a.Settings.ApplyPreferences(rows), nil }
	for _, id := range []string{"private-2", a.linkID("private-3"), a.linkID("private-4"), "link-old"} {
		out := ask(a, control.CLI, reqFor(a, "network.configure", control.NetworkEdit{Adapters: []string{id}}, false))
		if out.Error == nil || out.Error.Code != "invalid" {
			t.Fatal("invalid edit", id, out)
		}
	}
	id := a.linkID("private-2")
	edit := control.NetworkEdit{Mode: "tun", Strategy: "weighted", Adapters: []string{id}, Weights: map[string]int{id: 3}}
	before := a.Settings.Revisions()
	out := ask(a, control.CLI, reqFor(a, "network.configure", edit, true))
	var change control.NetworkChange
	if out.Error != nil || json.Unmarshal(out.Result, &change) != nil || change.State != "preview" || !change.RequiresApproval ||
		change.After.Mode != "tun" || len(change.Before.Adapters) != 2 || len(change.After.Adapters) != 1 ||
		change.After.Adapters[0].Weight != 3 || a.Settings.Revisions() != before || prompts != 0 {
		t.Fatal(out.Error, string(out.Result))
	}
	for _, text := range []string{"primary", "private-", "backup", "192.0.2."} {
		if strings.Contains(string(out.Result), text) {
			t.Fatal("private field", string(out.Result))
		}
	}
	r := reqFor(a, "network.configure", edit, false)
	r.AgentID = "old-instance"
	if got := ask(a, control.CLI, r); got.Error == nil || got.Error.Code != "stale" || prompts != 0 {
		t.Fatal(got)
	}
	for _, code := range []string{"denied", "stale"} {
		got := ask(a, control.CLI, reqFor(a, "network.configure", edit, false))
		if got.Error == nil || got.Error.Code != code || a.operations.LatestID(control.CLI) != "" || a.Settings.Cached().Mode != "proxy" {
			t.Fatal(got)
		}
	}
}

func TestCLIConfigurePersistsOnceAndRecoversOwnOperation(t *testing.T) {
	prompts := 0
	a := testAgent(t, func(context.Context, string) bool { prompts++; return true })
	mode := "proxy"
	if a.Settings.Cached().Mode == mode {
		mode = "tun"
	}
	r := reqFor(a, "network.configure", control.NetworkEdit{Mode: mode}, false)
	if got := ask(a, control.CLI, r); got.Error != nil {
		t.Fatal(got.Error)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	op, err := a.operations.Get(ctx, control.CLI, r.ID, true)
	if err != nil || op.State != "succeeded" || a.Settings.Cached().Mode != mode || !strings.Contains(string(op.Result), `"state":"saved"`) {
		t.Fatal(op, err)
	}
	if got := ask(a, control.CLI, r); got.Error != nil || prompts != 1 {
		t.Fatal("replayed", got.Error, prompts)
	}
	other := reqFor(a, "network.stop")
	if _, err = a.operations.Submit(control.Desktop, other, func(context.Context) (any, error) { return "private", nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = a.operations.Get(ctx, control.Desktop, other.ID, true); err != nil {
		t.Fatal(err)
	}
	got := ask(a, control.CLI, reqFor(a, "operation.current"))
	var last control.LatestOperation
	if got.Error != nil || json.Unmarshal(got.Result, &last) != nil || last.ID != r.ID || strings.Contains(string(got.Result), other.ID) {
		t.Fatal(string(got.Result))
	}
	if out := ask(a, control.CLI, reqFor(a, "operation.get", other.ID, false)); out.Error == nil || out.Error.Code != "unknown" {
		t.Fatal("other role exposed")
	}
	r.Params[0] = json.RawMessage(`{"strategy":"weighted"}`)
	if got := ask(a, control.CLI, r); got.Error == nil || got.Error.Code != "conflict" {
		t.Fatal("reused changed operation ID")
	}
}

func TestNetworkSummaryPrivacyAndAging(t *testing.T) {
	a := testAgent(t, nil)
	now := time.Now()
	s := observe.EngineSnapshot{Phase: "running", Mode: "tun", GatewayPaths: []observe.GatewayPath{
		{ExitID: "remote_private", SampledAt: now, GatewayTraffic: observe.GatewayTraffic{IfIndex: 30001, ServerID: "private", DownBPS: 8000000, RTTMS: 12.5, TCP: 1, State: "active"}},
		{ExitID: "remote_private", SampledAt: now, GatewayTraffic: observe.GatewayTraffic{IfIndex: 30002, ServerID: "private-backup", UpBPS: 7000000, UDP: 1, State: "active"}},
	}}
	g := a.gatewaySummary(s, now)
	if g.State != "observed" || g.Unit != "bit/s" || !g.AlternateInUse || len(g.Paths) != 2 || g.Paths[0].Alternate ||
		!g.Paths[1].Alternate || g.Paths[0].Down != 8000000 || g.Paths[0].RTT != 12.5 || g.Paths[0].Exit != g.Paths[1].Exit {
		t.Fatal(g)
	}
	old := a.gatewaySummary(s, now.Add(5*time.Second))
	if old.State != "stale" || old.AlternateInUse || old.Paths[0].ID != g.Paths[0].ID || old.Paths[0].Down != 0 || old.Paths[0].RTT != 0 || old.Paths[1].UDP != 0 {
		t.Fatal(old)
	}
	steam := steamSummary(true, services.SteamCDNStatus{CoreCommit: "private", RuntimeState: "private", Enabled: true, OriginalBytes: 400, Fallbacks: 2})
	b, _ := json.Marshal([]any{g, steam})
	if strings.Contains(string(b), "private") || strings.Contains(string(b), ":30001,") || strings.Contains(string(b), "if_index") ||
		steam.State != "unknown" || steam.OriginalBytes != 400 || steam.Fallbacks != 2 {
		t.Fatal(string(b))
	}
}

func TestNewNetworkRoutesStayCLIScoped(t *testing.T) {
	a := testAgent(t, nil)
	methods := []string{"network.configure", "network.settings", "gateway.status", "steam.summary", "rules.summary", "operation.current"}
	for _, method := range methods {
		for _, role := range []control.Role{control.MCP, control.Launcher, control.Desktop} {
			if method == "operation.current" && role == control.Desktop {
				continue
			}
			got := ask(a, role, reqFor(a, method))
			if got.Error == nil || got.Error.Code != "forbidden" {
				t.Fatal(role, method, got.Error)
			}
		}
		if method != "network.configure" {
			got := ask(a, control.CLI, reqFor(a, method))
			if got.Error != nil || !json.Valid(got.Result) {
				t.Fatal(method, got.Error)
			}
		}
	}
	if _, err := a.Settings.UpdateFields(config.Settings{DisableExternalControl: true}, []string{"disable_external_control"}); err != nil {
		t.Fatal(err)
	}
	for _, method := range methods {
		got := ask(a, control.CLI, reqFor(a, method))
		if got.Error == nil || got.Error.Code != "forbidden" {
			t.Fatal(method, got.Error)
		}
	}
}
