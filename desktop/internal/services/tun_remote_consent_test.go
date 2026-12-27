package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// A synthetic inventory and pairing file exercise preflight only. No node,
// key material, socket or privileged Core is needed.
func remotePreflightFixture(t *testing.T) (*EngineService, func(string)) {
	t.Helper()
	s := testPreflightEngine(t)
	s.tun.inspectPlatform = func(context.Context, bool) tunPlatformSnapshot {
		return tunPlatformSnapshot{PrivilegeBrokerAvailable: true, WFPReady: true}
	}
	links, _ := s.tun.listAdapters()
	links[0].IfIndex = 91
	state := s.settings.Routing()
	state.Rules = []routing.Rule{{MatchType: "ip", Value: "1.1.1.1/32", Outbound: "remote_test"}}
	if err := s.settings.CommitRouting(&state); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(filepath.Dir(s.settings.ConfigPath()), "multipath")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "plan.json")
	const data = `{"version":1,"nodes":[{"id":"test","endpoint":"8.8.8.8:7443","identity":"device","peer":"peer.pem"}],
		"adapters":[{"id":"a","source_ipv4":"192.168.10.20","if_index":91,"allow_nodes":["test"]}],
		"remote_exits":[{"id":"remote_test","node_id":"test","adapter_ids":["a"],"target":"1.1.1.1:443"}]}`
	write := func(endpoint string) {
		t.Helper()
		if endpoint == "" {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			return
		}
		if err := os.WriteFile(path, []byte(strings.Replace(data, "8.8.8.8", endpoint, 1)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("8.8.8.8")
	return s, write
}

func TestRemotePreflightPinsPairingUntilExecution(t *testing.T) {
	s, write := remotePreflightFixture(t)
	check, err := s.tun.Preflight(nil)
	if err != nil || !check.Ready {
		t.Fatal("expected ready fixture", err)
	}
	desktop, err := s.tun.ConfirmedPlan(check.ConfirmationID)
	if err != nil || len(desktop.remoteDigest) != 64 {
		t.Fatal("desktop did not pin the pairing", err)
	}
	links, _ := s.tun.listAdapters()
	external := ApprovedPlan{Revisions: s.settings.Revisions(), Adapters: PinAdapterConsent(links)}
	if err := external.PinRemotePlan(s.settings); err != nil || external.remoteDigest != desktop.remoteDigest {
		t.Fatal("external approval used a different pairing", err)
	}
	for _, value := range []any{desktop, external, check, s.tun.Latest()} {
		b, err := json.Marshal(value)
		if err != nil || bytes.Contains(b, []byte(desktop.remoteDigest)) {
			t.Fatal("pairing digest escaped its private approval")
		}
	}
	// Keep the exit, target, network inventory and settings revision intact.
	write("9.9.9.9")
	replaced, err := planForStart(s.settings.Cached(), links, true)
	if err != nil || len(replaced.remote) != 1 {
		t.Fatal("the replacement should be an otherwise valid plan", err)
	}
	if desktop.preflight.matches(replaced) || desktop.preflight.confirms(replaced, check) {
		t.Fatal("reinspection silently substituted a different node")
	}
	if _, err := s.tun.ConfirmedPlan(check.ConfirmationID); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("accepted obsolete confirmation", err)
	}
	if _, reused := s.tun.consumeRecentPreflight(links, nil); reused {
		t.Fatal("reused inspection after pairing edit")
	}
	// Never let a regression reach a real launch.
	s.runtimeAdapters = func() ([]AdapterView, error) { return nil, errors.New("unexpected scan") }
	for _, approved := range []*ApprovedPlan{desktop, &external} {
		if _, err := s.StartChecked(t.Context(), "tun", approved); !errors.Is(err, config.ErrPlanChanged) {
			t.Fatal("queued start outlived its approval", err)
		}
	}
	write("")
	if desktop.RemotePlanCurrent(s.settings) || external.RemotePlanCurrent(s.settings) {
		t.Fatal("missing pairing accepted")
	}
}

func TestCloudDefaultPreflightPinsPlanWithoutRules(t *testing.T) {
	s, _ := remotePreflightFixture(t)
	state := s.settings.Routing()
	state.Rules = nil
	if err := s.settings.CommitRouting(&state); err != nil {
		t.Fatal(err)
	}
	if _, err := s.settings.UpdateFields(config.Settings{DefaultOutbound: "remote_test"}, []string{"default_outbound"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(s.settings.ConfigPath()), "multipath", "plan.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write := func(grant string) {
		t.Helper()
		if err := os.WriteFile(path, bytes.Replace(original, []byte("1.1.1.1:443"), []byte(grant), 1), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, grant := range []string{"1.1.1.1:443", "public"} {
		write(grant)
		if check, err := s.tun.Preflight(nil); err != nil || check.Ready || check.ConfirmationID != "" {
			t.Fatal("narrow grant was promoted to a global exit", check, err)
		}
	}
	write("dual")
	check, err := s.tun.Preflight(nil)
	if err != nil || !check.Ready {
		t.Fatal("valid cloud default blocked", check, err)
	}
	desktop, err := s.tun.ConfirmedPlan(check.ConfirmationID)
	if err != nil || len(desktop.remoteDigest) != 64 {
		t.Fatal("cloud default did not pin the plan", err)
	}
	var external ApprovedPlan
	if err := external.PinRemotePlan(s.settings); err != nil || external.remoteDigest != desktop.remoteDigest {
		t.Fatal("automation did not pin the cloud default", err)
	}
	write("public")
	if _, err := s.tun.ConfirmedPlan(check.ConfirmationID); !errors.Is(err, config.ErrPlanChanged) || external.RemotePlanCurrent(s.settings) {
		t.Fatal("obsolete pairing remained approved", err)
	}
}

func TestCloudDefaultPinsApprovedSlotsUntilWorkerLaunch(t *testing.T) {
	s, _ := remotePreflightFixture(t)
	state := s.settings.Routing()
	state.Rules = nil
	if err := s.settings.CommitRouting(&state); err != nil {
		t.Fatal(err)
	}
	const exit = "remote_gw_aaaaaaaaaaaaaaaaaaaa"
	if _, err := s.settings.UpdateFields(config.Settings{DefaultOutbound: exit}, []string{"default_outbound"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(s.settings.ConfigPath()), "multipath", "plan.json")
	const data = `{"version":1,"managed_by":"gateway-v1","nodes":[
		{"id":"gw_aaaaaaaaaaaaaaaaaaaa","endpoint":"8.8.8.8:7443","identity":"a","peer":"a/pem"},
		{"id":"gw_bbbbbbbbbbbbbbbbbbbb","endpoint":"9.9.9.9:7443","identity":"b","peer":"b/pem"}],
		"adapters":[{"id":"a","if_index":92,"source_ipv4":"10.0.0.2","allow_nodes":["gw_aaaaaaaaaaaaaaaaaaaa"]},
		{"id":"b","if_index":91,"source_ipv4":"192.168.10.20","allow_nodes":["gw_bbbbbbbbbbbbbbbbbbbb"]}],
		"remote_exits":[{"id":"remote_gw_aaaaaaaaaaaaaaaaaaaa","node_id":"gw_aaaaaaaaaaaaaaaaaaaa","adapter_ids":["a"],"target":"dual","server_selection":"failover","fallback_ids":["gw_bbbbbbbbbbbbbbbbbbbb"]},
		{"id":"remote_gw_bbbbbbbbbbbbbbbbbbbb","node_id":"gw_bbbbbbbbbbbbbbbbbbbb","adapter_ids":["b"],"target":"dual"}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	check, err := s.tun.Preflight(nil)
	if err != nil || !check.Ready {
		t.Fatal("standby not available", err, check)
	}
	expected, err := s.tun.ConfirmedPlan(check.ConfirmationID)
	if err != nil || expected.preflight.approvedSlots[exit] != "01" {
		t.Fatal("preflight did not capture the standby NIC", err)
	}
	links, _ := s.tun.listAdapters()
	plan, err := planForStart(s.settings.Cached(), links, true)
	if err != nil || len(plan.remote) != 1 || !expected.preflight.matches(plan) {
		t.Fatal("inconsistent startup grant", err)
	}
	// Use an intentionally retired worker. No listening socket or external
	// connection is required to inspect its private startup request.
	seen := make(chan engineclient.MultipathRequest, 1)
	run := func(_ context.Context, req engineclient.MultipathRequest, _ func(*engineclient.MultipathProxy)) engineclient.MultipathReply {
		seen <- req
		return engineclient.MultipathReply{State: "error"}
	}
	if _, _, err := startTUNRoutes(t.Context(), path, plan, run); !errors.Is(err, errTUNRemote) || len(seen) != 1 {
		t.Fatal("expected one worker startup", err)
	}
	if req := <-seen; req.ApprovedSlots != "01" || req.ExitID != exit || req.PlanSHA256 != expected.remoteDigest {
		t.Fatal("child received a different approval")
	}
	// A new allowed route-only adapter is outside the aggregation pool.
	// Its appearance must still invalidate the old desktop confirmation.
	links = append(links, AdapterView{ID: "new", Name: "standby", Kind: "wifi", Allowed: true, Operational: true, IfIndex: 92, Address: "10.0.0.2"})
	replaced, err := planForStart(s.settings.Cached(), links, true)
	if err != nil || replaced.approvedSlots[exit] != "11" || expected.preflight.matches(replaced) {
		t.Fatal("preflight allowed an extra NIC", err)
	}
	if _, reused := s.tun.consumeRecentPreflight(replaced.bindings, replaced.approvedSlots); reused {
		t.Fatal("reused approval for a changed adapter mask")
	}
}

func TestRemotePreflightRejectsChangeDuringInspection(t *testing.T) {
	s, write := remotePreflightFixture(t)
	s.tun.inspectPlatform = func(context.Context, bool) tunPlatformSnapshot {
		write("9.9.9.9")
		return tunPlatformSnapshot{PrivilegeBrokerAvailable: true, WFPReady: true}
	}
	if check, err := s.tun.Preflight(nil); !errors.Is(err, config.ErrPlanChanged) || check.ConfirmationID != "" {
		t.Fatal("offered confirmation for a replaced pairing", err)
	}
}

func TestRemotePreflightRechecksApprovedPlanAfterRescan(t *testing.T) {
	s, write := remotePreflightFixture(t)
	links, _ := s.tun.listAdapters()
	approved := ApprovedPlan{Revisions: s.settings.Revisions(), Adapters: PinAdapterConsent(links)}
	if err := approved.PinRemotePlan(s.settings); err != nil {
		t.Fatal(err)
	}
	// The first comparison at dequeue succeeds. Change the node before
	// the lifecycle gate is reacquired, keeping the OS inventory unchanged.
	inspected := false
	s.tun.inspectPlatform = func(context.Context, bool) tunPlatformSnapshot {
		inspected = true
		write("9.9.9.9")
		return tunPlatformSnapshot{} // no broker, even on regression
	}
	if _, err := s.StartChecked(t.Context(), "tun", &approved); !errors.Is(err, config.ErrPlanChanged) || !inspected {
		t.Fatal("late pairing change escaped validation", err)
	}
}
