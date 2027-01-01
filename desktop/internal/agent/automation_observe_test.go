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
	if original.Error != nil || strings.Contains(string(original.Result), "system_proxy") || !strings.Contains(string(original.Result), `"sample_valid":false`) {
		t.Fatal(string(original.Result))
	}
}

func TestMCPMatchesLiveRatesWithoutCLIOnlyData(t *testing.T) {
	a := testAgent(t, nil)
	if err := a.Settings.UpdateSelectedAdapters([]string{"private-id", "offline-id"}); err != nil {
		t.Fatal(err)
	}
	inventory := []services.AdapterView{{ID: "private-id", Name: "private-name", Address: "192.0.2.4", Operational: true, Selected: true, Weight: 1, Kind: "wifi"}}
	s := observe.EngineSnapshot{Phase: "running", Mode: "tun", SampledAt: time.Now(), SessionID: "private-session",
		TUNConnectivity: "verified", RateValid: true, DownloadBPS: 500, UploadBPS: 200,
		Adapters: []observe.AdapterRuntime{{ID: "private-id", PoolMember: true, RateValid: true, HealthState: "probing", DownloadBPS: 500, UploadBPS: 200, Connections: 2}}}
	for _, state := range []string{"valid", "no-rate", "stale", "cleanup", "stopped", "unknown-health"} {
		current := s
		current.Adapters = append([]observe.AdapterRuntime(nil), s.Adapters...)
		switch state {
		case "no-rate":
			current.RateValid, current.Adapters[0].RateValid = false, false
		case "stale":
			current.Stale = true
		case "cleanup":
			current.CleanupPending = true
		case "stopped":
			current.Phase = "stopped"
		case "unknown-health":
			current.Adapters[0].HealthState = "private-error"
		}
		got := publicView(observe.View{Snapshot: current})
		rows := a.linksFor(current, inventory, true, false)
		if len(rows) != 1 || rows[0].ID != a.linkID("private-id") {
			t.Fatalf("%s: unexpected inventory %+v", state, rows)
		}
		l := rows[0]
		raw, err := json.Marshal([]any{got, rows})
		if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "192.0.2") ||
			l.IPv4Available != nil || got.SessionID != "" || got.Connectivity != "" || l.Online == nil || !*l.Online {
			t.Fatalf("%s: %s %v", state, raw, err)
		}
		valid := state == "valid" || state == "unknown-health"
		live := valid || state == "no-rate"
		if l.SampleValid == nil || got.SampleValid == nil || *l.SampleValid != valid || *got.SampleValid != valid ||
			l.Participating == nil || *l.Participating != live || l.SampledAt.Equal(s.SampledAt) != live ||
			l.Download != got.Download || l.Upload != got.Upload || valid && (l.Download != 500 || l.Upload != 200) ||
			!valid && (l.Download != 0 || l.Upload != 0) || !live && l.Connections != 0 ||
			(l.Health == "probing") != (live && state != "unknown-health") {
			t.Fatalf("%s: %s", state, raw)
		}
	}
}

func TestSelectedLinkFindingsDistinguishUnavailableFromIdle(t *testing.T) {
	row := link{ID: "link-a", Online: new(true), Participating: new(true), SampleValid: new(true), SampledAt: time.Now(), Health: "healthy"}
	for _, tc := range []struct {
		name, code string
		active     bool
		change     func(*link)
	}{
		{"zero-rate", "", true, nil},
		{"no-scan", "", true, func(l *link) { l.Online = nil }},
		{"stopped", "", false, func(l *link) { l.SampledAt = time.Time{} }},
		{"offline", "link_offline", true, func(l *link) { l.Online = new(false) }},
		{"unobserved", "link_unobserved", true, func(l *link) { l.SampledAt = time.Time{}; l.Participating = new(false) }},
		{"not-in-pool", "link_not_participating", true, func(l *link) { l.Participating = new(false) }},
		{"cooldown", "link_cooldown", true, func(l *link) { l.Health = "cooldown" }},
		{"missing-rate", "link_no_rate", true, func(l *link) { l.SampleValid = new(false) }},
	} {
		current := row
		if tc.change != nil {
			tc.change(&current)
		}
		got, ok := selectedLinkFinding(current, tc.active)
		if ok != (tc.code != "") || got.Code != tc.code || ok && (got.LinkID != row.ID || got.Hint == "") {
			t.Errorf("%s: %+v, %v", tc.name, got, ok)
		}
	}
}

func TestReportAssociatesOfflineFindingWithAnonymousSelection(t *testing.T) {
	a := testAgent(t, nil)
	const id = "missing-private-device"
	if err := a.Settings.UpdateSelectedAdapters([]string{id}); err != nil {
		t.Fatal(err)
	}
	resp := ask(a, control.CLI, reqFor(a, "report"))
	var report control.SupportReport
	if resp.Error != nil || json.Unmarshal(resp.Result, &report) != nil || strings.Contains(string(resp.Result), id) {
		t.Fatal("missing or unredacted report", resp.Error)
	}
	var unavailable, offline bool
	for _, f := range report.Issues {
		unavailable = unavailable || f.Code == "inventory_unavailable"
		offline = offline || f.Code == "link_offline" && f.LinkID == a.linkID(id)
	}
	if unavailable == offline {
		t.Fatal("a failed scan cannot establish offline status", report.Issues)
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
	view.Snapshot.RateSampledAt = now.Add(-100 * time.Millisecond)
	sample := a.traffic(view)
	if !sample.RateSampledAt.Equal(view.Snapshot.RateSampledAt) || !sample.SampledAt.Equal(now) {
		t.Fatal("lost distinct rate and snapshot timestamps", sample)
	}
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
