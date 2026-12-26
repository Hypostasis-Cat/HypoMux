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
	if _, reused := s.tun.consumeRecentPreflight(links); reused {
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
