//go:build windows

package agent

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

// Only run on explicit request. Nothing is read from the user's settings,
// and no address, server name, native detail or access token goes into logs.
func TestWindowsPhysicalNATSummary(t *testing.T) {
	if os.Getenv("HYPOMUX_RUN_NAT_TEST") != "1" {
		t.Skip("set HYPOMUX_RUN_NAT_TEST=1 and HYPOMUX_NETWORK_TEST_ADAPTER for a live IPv4 STUN probe")
	}
	name := os.Getenv("HYPOMUX_NETWORK_TEST_ADAPTER")
	if name == "" {
		t.Fatal("an explicit adapter is required")
	}
	a := testAgent(t, nil)
	rows, err := a.Adapters.List()
	if err != nil {
		t.Fatal("adapter scan failed")
	}
	index := slices.IndexFunc(rows, func(r services.AdapterView) bool {
		return r.Name == name && !r.IsVirtual && r.Operational && r.Address != ""
	})
	if index < 0 {
		t.Fatal("selected physical IPv4 adapter is unavailable")
	}
	id := rows[index].ID
	if err := a.Settings.UpdateSelectedAdapters([]string{id}); err != nil {
		t.Fatal("temporary profile setup failed")
	}
	rows, err = a.Adapters.List()
	if err != nil {
		t.Fatal("adapter rescan failed")
	}
	plan := services.ApprovedPlan{Revisions: a.Settings.Revisions(), Adapters: services.PinAdapterConsent(rows)}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	result, err := a.diagnostics.RunApprovedNAT(ctx, id, plan)
	if err != nil {
		t.Fatal("live NAT probe failed before classification")
	}
	out := ask(a, control.CLI, reqFor(a, "nat.summary"))
	var data control.NATSummary
	if out.Error != nil || json.Unmarshal(out.Result, &data) != nil || data.Adapter != a.linkID(id) || data.State != result.State || data.CompletedAt.IsZero() ||
		data.MappingObserved == nil || *data.MappingObserved != (result.PublicEndpoint != "") {
		t.Fatal("missing or mismatched CLI NAT summary")
	}
	fw := a.diagnostics.NATFirewallState()
	t.Logf("state=%s type=%s mapping=%s filtering=%s classified_in_ms=%d attempts=%v mapped_endpoint_observed=%t firewall_limited=%t firewall_enabled=%t udp_rule=%t",
		data.State, data.NATType, data.Mapping, data.Filtering, data.DurationMS, data.Attempts, result.PublicEndpoint != "", data.FirewallLimited, fw.Enabled, fw.Allowed)
	if data.State != "completed" && data.State != "inconclusive" {
		t.Fatal("no final probe state")
	}
	if data.State == "inconclusive" {
		t.Log("No reliable NAT classification. Do not count this as a successful classification.")
	}
}
