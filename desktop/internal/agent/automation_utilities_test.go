package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestCLIPermissionsEnforceEachGroupAcrossRestarts(t *testing.T) {
	a := testAgent(t, nil)
	groups := map[string][]string{
		"disable_cli_network":   {"network.start", "network.stop"},
		"disable_cli_configure": {"network.configure", "scheduling.set"},
		"disable_cli_probe":     {"diagnostics.probe"},
		"disable_cli_nat":       {"nat.probe"},
		"disable_cli_hotspot":   {"sharing.start", "sharing.stop"},
	}
	hello := func(role control.Role) control.Hello {
		r := ask(a, role, reqFor(a, "hello"))
		var h control.Hello
		if r.Error != nil || json.Unmarshal(r.Result, &h) != nil {
			t.Fatal(r.Error)
		}
		return h
	}
	desktop, mcp, initial := hello(control.Desktop), hello(control.MCP), hello(control.CLI)
	for key, methods := range groups {
		rev := a.Settings.Revisions()
		patch := func(off bool) {
			out := ask(a, control.Desktop, reqFor(a, "config.patch", map[string]bool{key: off}, []string{key}))
			if out.Error != nil {
				t.Fatal(out.Error)
			}
		}
		patch(true)
		if a.Settings.Revisions().Automation == rev.Automation || config.New().Cached().CLIRestrictions != a.Settings.Cached().CLIRestrictions {
			t.Fatal("unsaved restriction", key)
		}
		h := hello(control.CLI)
		if !slices.Equal(h.DisabledMethods, methods) || len(h.Methods) != len(initial.Methods)-len(methods) {
			t.Fatal(key, h)
		}
		for _, m := range methods {
			if slices.Contains(h.Methods, m) {
				t.Fatal("advertised disabled command", m)
			}
			if out := ask(a, control.CLI, reqFor(a, m)); out.Error == nil || out.Error.Code != "forbidden" {
				t.Fatal("direct call bypassed policy", m, out.Error)
			}
		}
		if !slices.Equal(hello(control.Desktop).Methods, desktop.Methods) || !slices.Equal(hello(control.MCP).Methods, mcp.Methods) {
			t.Fatal("changed another role")
		}
		if out := ask(a, control.CLI, reqFor(a, "config.patch", map[string]bool{key: false}, []string{key})); out.Error == nil || out.Error.Code != "forbidden" {
			t.Fatal("CLI reauthorized itself")
		}
		patch(false)
		if !slices.Equal(hello(control.CLI).Methods, initial.Methods) || config.New().Cached().CLIRestrictions != (config.CLIRestrictions{}) {
			t.Fatal("failed to reset", key)
		}
	}
}

func TestCLISessionChangeInvalidatesNetworkApproval(t *testing.T) {
	for _, method := range []string{"network.start", "network.stop", "scheduling.set"} {
		t.Run(method, func(t *testing.T) {
			var a *Agent
			a = testAgent(t, func(context.Context, string) bool {
				if _, err := a.Engine.Stop(); err != nil {
					t.Fatal(err)
				}
				return true
			})
			r := reqFor(a, method)
			if method == "scheduling.set" {
				r = reqFor(a, method, "weighted", false)
			}
			out := ask(a, control.CLI, r)
			if out.Error == nil || out.Error.Code != "stale" || a.operations.LatestID(control.CLI) != "" {
				t.Fatal("approval applied to a different session", out.Error)
			}
		})
	}
}

func TestCLINetworkStopRefusesOldSessionsBeforeConfirmation(t *testing.T) {
	a := testAgent(t, func(context.Context, string) bool { t.Error("unexpected approval for old session"); return false })
	for _, tc := range []struct{ id, code string }{{"", "invalid"}, {"session-old", "stale"}, {strings.Repeat("a", 97), "invalid"}} {
		out := ask(a, control.CLI, reqFor(a, "network.stop", tc.id))
		if out.Error == nil || out.Error.Code != tc.code || a.operations.Current().ID != "" {
			t.Fatal(tc, out.Error)
		}
	}
	for _, role := range []control.Role{control.CLI, control.Desktop, control.MCP, control.Launcher} {
		var h control.Hello
		out := ask(a, role, reqFor(a, "hello"))
		if out.Error != nil || json.Unmarshal(out.Result, &h) != nil || (role == control.CLI) != h.SessionStop {
			t.Fatal("unexpected session capability", role)
		}
	}
}

func TestCLISchedulingPreviewUsesSavedStrategyWhenStopped(t *testing.T) {
	a := testAgent(t, nil)
	if _, err := a.Settings.UpdateHomeStrategy("proxy", false, nil, nil, "latency-first"); err != nil {
		t.Fatal(err)
	}
	out := ask(a, control.CLI, reqFor(a, "scheduling.set", "weighted", true))
	var preview struct {
		Current string
		Effect  string `json:"existing_connections"`
	}
	if out.Error != nil || json.Unmarshal(out.Result, &preview) != nil || preview.Current != "latency-first" || preview.Effect != "none" {
		t.Fatal("incorrect stopped preview", string(out.Result), out.Error)
	}
}

func TestNATProbeRejectsRawIDsAndRevocationDuringApproval(t *testing.T) {
	opened := make(chan struct{})
	a := testAgent(t, func(ctx context.Context, prompt string) bool {
		if !strings.Contains(prompt, "STUN") || !strings.Contains(prompt, "Ethernet") {
			t.Error(prompt)
		}
		close(opened)
		<-ctx.Done()
		return true
	})
	rows := []services.AdapterView{{ID: "private", Name: "Ethernet", Operational: true, Selected: true, Address: "192.0.2.1"},
		{ID: "unselected", Operational: true, Allowed: true, Address: "192.0.2.2"}, {ID: "offline", Selected: true, Address: "192.0.2.3"},
		{ID: "ipv6only", Operational: true, Selected: true, SourceIPv6: "2001:db8::1"}}
	a.approvalInventory = func() ([]services.AdapterView, error) { return rows, nil }
	for _, id := range []string{"private", a.linkID("unselected"), a.linkID("offline"), a.linkID("ipv6only"), ""} {
		if out := ask(a, control.CLI, reqFor(a, "nat.probe", id)); out.Error == nil || out.Error.Code != "invalid" {
			t.Fatal(out)
		}
	}
	id := a.linkID("private")
	if out := ask(a, control.CLI, reqFor(a, "nat.probe", id, "custom")); out.Error == nil || out.Error.Code != "invalid" {
		t.Fatal("custom destination accepted")
	}
	r := reqFor(a, "nat.probe", id)
	stale := r
	stale.AgentID = ""
	if out := ask(a, control.CLI, stale); out.Error == nil || out.Error.Code != "stale" {
		t.Fatal("accepted unpinned request")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	done := make(chan control.Response, 1)
	go func() { done <- a.Handle(ctx, control.Peer{Role: control.CLI}, r) }()
	select {
	case <-opened:
	case <-ctx.Done():
		t.Fatal("no prompt")
	}
	if out := ask(a, control.Desktop, reqFor(a, "config.patch", map[string]bool{"disable_cli_nat": true}, []string{"disable_cli_nat"})); out.Error != nil {
		t.Fatal(out.Error)
	}
	select {
	case out := <-done:
		if out.Error == nil || out.Error.Code != "forbidden" || a.diagnostics.NATLatest().State != "idle" {
			t.Fatal("approval survived revocation", out.Error)
		}
	case <-ctx.Done():
		t.Fatal("revocation didn't cancel prompt")
	}
}

func TestUtilitiesRedactIdentitiesAndDoNotElevate(t *testing.T) {
	a := testAgent(t, func(context.Context, string) bool { t.Error("unexpected approval"); return false })
	h := hotspotSummary(services.HotspotStatus{State: "running", SSID: "private", SessionID: "private", Clients: 3, SharingCheck: "private",
		Band: "private", HotspotAdapterID: "private", GatewayAddress: "192.0.2.22", Devices: []services.HotspotDevice{{MAC: "private"}}})
	n := a.natSummary(services.NATDetectionResult{State: "inconclusive", Name: "private", Server: "private", AdapterID: "private",
		PublicEndpoint: "192.0.2.22", Detail: "private", NATType: "private", MappingBehavior: "private", HostFirewallLimited: true,
		Attempts: []services.NATProbeAttempt{{Server: "private", Code: "host_firewall", Detail: "private"}, {Code: "private"}}})
	raw, _ := json.Marshal([]any{n, h})
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "192.0.2.") || h.Clients != 3 || h.SharingVerified || !h.GatewayReady || h.SharingCheck != "" ||
		n.Adapter != a.linkID("private") || n.MappingObserved == nil || !*n.MappingObserved || !n.FirewallLimited || !slices.Equal(n.Attempts, []string{"host_firewall", "unknown"}) {
		t.Fatal(string(raw))
	}
	before := a.Settings.Revisions()
	for _, method := range []string{"sharing.summary", "nat.summary", "nat.firewall.summary", "wfp.summary", "sharing.start", "sharing.stop", "nat.probe"} {
		for _, role := range []control.Role{control.MCP, control.Launcher, control.Desktop} {
			if out := ask(a, role, reqFor(a, method)); out.Error == nil || out.Error.Code != "forbidden" {
				t.Fatal(role, method)
			}
		}
		if strings.HasSuffix(method, ".summary") {
			out := ask(a, control.CLI, reqFor(a, method))
			if out.Error != nil || !json.Valid(out.Result) {
				t.Fatal(method, out.Error)
			}
		}
	}
	for _, method := range []string{"sharing.start", "sharing.stop"} {
		for _, dry := range []bool{true, false} {
			if out := ask(a, control.CLI, reqFor(a, method, dry)); out.Error == nil || out.Error.Code != "conflict" {
				t.Fatal(method, out.Error)
			}
		}
		if out := ask(a, control.CLI, reqFor(a, method, map[string]string{"password": "private"})); out.Error == nil || out.Error.Code != "invalid" {
			t.Fatal("credential accepted")
		}
	}
	for _, method := range []string{"hotspot.session", "hotspot.preferences", "hotspot.start", "hotspot.stop", "nat.allow", "nat.run", "nat.add", "maintenance.wfp"} {
		if out := ask(a, control.CLI, reqFor(a, method)); out.Error == nil || out.Error.Code != "forbidden" {
			t.Fatal("privileged endpoint", method)
		}
	}
	if before != a.Settings.Revisions() || a.operations.LatestID(control.CLI) != "" {
		t.Fatal("read mutated settings or network")
	}
}
