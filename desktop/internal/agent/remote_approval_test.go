package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestRemoteApprovalRejectsEditedPairingBeforeSubmit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	a := &Agent{Settings: config.New(), approvalInventory: func() ([]services.AdapterView, error) {
		return []services.AdapterView{{ID: "fixture", Selected: true}}, nil
	}}
	state := a.Settings.Routing()
	state.Rules = []routing.Rule{{MatchType: "ip", Value: "1.1.1.1/32", Outbound: "remote_test"}}
	if err := a.Settings.CommitRouting(&state); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "multipath"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "multipath", "plan.json")
	const plan = `{"version":1,"nodes":[],"adapters":[],"remote_exits":[]}`
	if err := os.WriteFile(path, []byte(plan), 0600); err != nil {
		t.Fatal(err)
	}
	approved, submitted := false, false
	a.host.Approve = func(context.Context, string) bool {
		approved = true
		if err := os.WriteFile(path, []byte(plan+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return true
	}
	request := func(mode, method string) error {
		_, err := a.withApproval(t.Context(), control.Peer{Role: control.CLI}, "fixture", a.Settings.Revisions(), mode, method,
			func(services.ApprovedPlan) (control.Operation, error) {
				submitted = true
				return control.Operation{}, nil
			})
		return err
	}
	var failure *control.Error
	if err := request("tun", "network.start"); !errors.As(err, &failure) || failure.Code != "stale" || !approved || submitted {
		t.Fatal("ignored a plan edit during the approval prompt", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	a.host.Approve = func(context.Context, string) bool { return true }
	for _, tc := range [][2]string{{"tun", "network.stop"}, {"proxy", "network.start"}, {"tun", "scheduling.set"}} {
		submitted = false
		if err := request(tc[0], tc[1]); err != nil || !submitted {
			t.Fatal("unrelated operation depended on the pairing file", tc, err)
		}
	}
}
