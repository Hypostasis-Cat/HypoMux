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

func TestCLIReportsOnlyCommittedProxyListeners(t *testing.T) {
	a := testAgent(t, nil)
	a.cancel()
	a.workers.Wait()
	s := observe.EngineSnapshot{Phase: "running", Mode: "proxy", SessionID: "session-current", SampledAt: time.Now(), Strategy: "weighted", CoreConnected: true, CoreVersion: "dev",
		ActiveProxy: &observe.ProxySession{HTTPPort: 29501, SOCKSPort: 29502, SystemProxyTakeover: false}, Reason: "private-error"}
	a.state.Publish(s)
	for _, method := range []string{"status", "report", "traffic", "version", "proxy.show"} {
		out := ask(a, control.CLI, reqFor(a, method))
		if strings.Contains(string(out.Result), "session-current") != (method == "status" || method == "traffic") {
			t.Fatal("unexpected session exposure", method)
		}
		if out.Error != nil || strings.Contains(string(out.Result), "private-error") || strings.Contains(string(out.Result), "29501") != (method == "proxy.show") {
			t.Fatal(method, out.Error, string(out.Result))
		}
		if method == "status" && !strings.Contains(string(out.Result), `"system_proxy_takeover":false`) {
			t.Fatal(string(out.Result))
		}
	}
	for _, mode := range []string{"stopped", "stale", "tun", "cleanup", "stopping"} {
		current := s
		switch mode {
		case "tun":
			current.Mode = "tun"
		case "stale":
			current.Stale = true
		case "cleanup":
			current.CleanupPending = true
		default:
			current.Phase = mode
		}
		p := proxyStatus(current)
		if p.Active || p.HTTPPort != 0 || p.SOCKSPort != 0 || cliStatus(current).SystemProxyTakeover != nil {
			t.Error(mode, p)
		}
	}
	for _, method := range []string{"version", "report", "diagnostics.summary", "diagnostics.probe", "proxy.show", "tun.check", "traffic", "traffic.wait"} {
		if out := ask(a, control.MCP, reqFor(a, method)); out.Error == nil || out.Error.Code != "forbidden" {
			t.Fatal("MCP gained access", method)
		}
	}
	original := ask(a, control.MCP, reqFor(a, "status"))
	if strings.Contains(string(original.Result), "session_id") {
		t.Fatal("MCP was given a CLI stop identifier")
	}
	if original.Error != nil || strings.Contains(string(original.Result), "system_proxy") || strings.Contains(string(original.Result), "sample_valid") {
		t.Fatal(string(original.Result))
	}
}

func TestCLIHealthAndMissingSamples(t *testing.T) {
	a := testAgent(t, nil)
	if err := a.Settings.UpdateSelectedAdapters([]string{"card", "disconnected"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s := observe.EngineSnapshot{Phase: "running", Mode: "tun", TUNConnectivity: "unverified", IPv4OnlyFallback: true, SampledAt: now, Reason: "private-error",
		Adapters: []observe.AdapterRuntime{{ID: "card", Kind: "wifi", RateValid: true, PoolMember: true, HealthState: "cooldown"}}}
	view := observe.View{Sequence: 8, Snapshot: s}
	sample := a.traffic(view)
	if sample.Sequence != 8 || sample.Connectivity != "unverified" || !sample.IPv4OnlyFallback || len(sample.Adapters) != 2 {
		t.Fatal(sample)
	}
	known, missing := sample.Adapters[0], sample.Adapters[1]
	if !*known.SampleValid || !*known.Participating || known.Download != 0 || known.Health != "cooldown" || !known.SampledAt.Equal(now) || *missing.SampleValid || !missing.Selected || *missing.Participating {
		t.Fatal(sample)
	}
	inv := []services.AdapterView{{ID: "card", Kind: "wifi", Operational: true, Address: "192.0.2.2", Selected: true, Weight: 1, Name: "secret"}}
	rows := a.linksFor(s, inv, true, true)
	if rows[0].ID != known.ID || !*rows[0].Online || !*rows[0].IPv4Available || *rows[1].Online || *rows[1].IPv4Available || *rows[1].SampleValid {
		t.Fatal(rows)
	}
	noAddress := inv[0]
	noAddress.Address = ""
	unusable := a.linksFor(s, []services.AdapterView{noAddress}, true, true)[0]
	if *unusable.Online || *unusable.Participating || *unusable.SampleValid {
		t.Fatal("unusable link inherited previous sample", unusable)
	}
	s.Stale = true
	s.Adapters[0].DownloadBPS = 111
	stale := a.linksFor(s, inv, true, true)
	if *stale[0].SampleValid || stale[0].Download != 0 || cliStatus(s).Connectivity != "unknown" {
		t.Fatal(stale)
	}
	if len(a.linksFor(s, inv, true, false)) != 1 {
		t.Fatal("offline selection leaked into MCP")
	}
}

func TestCLIReportsRedactNativeDetails(t *testing.T) {
	a := testAgent(t, nil)
	const secret = "private-string-192.0.2.4"
	diag := a.diagnosticSummary(services.DiagnosticSnapshot{State: "completed", Total: 1, Completed: 1, Error: secret, TargetIP: secret, Results: []services.DiagnosticResult{{
		AdapterID: secret, Name: secret, Address: secret, TargetIP: secret, SourceIPv6: secret, BoundTCPDetail: secret, Note: secret,
		Status: "limited", LossRate: -1, Checks: []services.DiagnosticCheck{{Key: "gateway", Level: "warn", Detail: secret, Reason: secret}, {Key: secret, Level: "warn", Detail: secret}},
	}}})
	p := a.preflightSummary(services.TunPreflightSnapshot{CheckedAt: time.Now(), ConfirmationID: secret, ForeignTUN: secret, SelectedAdapterIDs: []string{secret},
		Issues: []services.TunPreflightIssue{{Code: "no_adapter", Level: "blocker", Title: secret, Detail: secret}, {Code: secret, Level: secret, Detail: secret}}})
	raw, err := json.Marshal([]any{diag, p})
	if err != nil || strings.Contains(string(raw), secret) || !strings.Contains(string(raw), "gateway") || !strings.Contains(string(raw), "no_adapter") ||
		diag.Results[0].LossRate != nil || diag.Results[0].ID != p.Selected[0] || !strings.HasPrefix(p.Selected[0], "link-") {
		t.Fatal(string(raw), err)
	}
}

func TestCLIDiagnosticsRequireConsentAndSelectedLink(t *testing.T) {
	var prompts int
	a := testAgent(t, func(ctx context.Context, text string) bool {
		prompts++
		if !strings.Contains(text, "TCP/TLS") || !strings.Contains(text, "cli") {
			t.Error(text)
		}
		return false
	})
	a.approvalInventory = func() ([]services.AdapterView, error) {
		return []services.AdapterView{
			{ID: "private", Name: "local", Selected: true, Operational: true, Address: "192.0.2.4"},
			{ID: "other", Allowed: true, Operational: true, Address: "192.0.2.5"},
		}, nil
	}
	for _, id := range []string{"private", a.linkID("other"), "link-missing"} {
		if out := ask(a, control.CLI, reqFor(a, "diagnostics.probe", []string{id})); out.Error == nil || out.Error.Code != "invalid" {
			t.Fatal(out)
		}
	}
	for _, method := range []string{"diagnostics.summary", "report"} {
		if out := ask(a, control.CLI, reqFor(a, method)); out.Error != nil || !strings.Contains(string(out.Result), `"state":"idle"`) {
			t.Fatal(out.Error, string(out.Result))
		}
	}
	if prompts != 0 {
		t.Fatal("prompted for passive or invalid request")
	}
	out := ask(a, control.CLI, reqFor(a, "diagnostics.probe", []string{a.linkID("private")}))
	if out.Error == nil || out.Error.Code != "denied" || prompts != 1 || a.diagnostics.Latest().State != "idle" {
		t.Fatal(out, prompts)
	}
	_, err := a.Settings.UpdateFields(config.Settings{DisableExternalControl: true}, []string{"disable_external_control"})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"version", "proxy.show", "traffic", "traffic.wait", "report", "tun.check", "diagnostics.probe", "diagnostics.summary"} {
		if out := ask(a, control.CLI, reqFor(a, method)); out.Error == nil || out.Error.Code != "forbidden" {
			t.Fatal("disabled automation allowed", method)
		}
	}
}
