//go:build windows && multipathintegration

package services

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/mpcatalog"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// Compile beside the Core and the lab CLIs. Only authenticate on loopback:
// no CONNECT, external QUIC packet, system service, DNS request or TUN.
func TestTUNRemoteSibling(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HYPOMUX_DATA_DIR", root)
	t.Setenv("USERPROFILE", t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "multipath")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for tool, name := range map[string]string{"hypomux-server.exe": "node", "hypomux-mpbench.exe": "device"} {
		cmd := exec.CommandContext(t.Context(), filepath.Join(filepath.Dir(exe), tool), "init", "-identity", name)
		cmd.Dir = dir
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	}
	const grant = `{"version":1,"nodes":[{"id":"lab","endpoint":"8.8.8.8:7443","identity":"device","peer":"node/identity.pem"}],"adapters":[{"id":"a","source_ipv4":"192.0.2.10","if_index":1073741824,"allow_nodes":["lab"]}],"remote_exits":[{"id":"remote_x","node_id":"lab","adapter_ids":["a"],"target":"1.1.1.1:443"}]}`
	t.Run("fixed", func(t *testing.T) {
		checkSiblingRoute(t, root, grant, routing.Rule{MatchType: "ip", Value: "1.1.1.1", Outbound: "remote_x"})
	})
	t.Run("approved-backup-only", func(t *testing.T) {
		// Use the same throwaway credential in both fixture rows. Neither
		// dummy address can be contacted before SOCKS CONNECT.
		const plan = `{"version":1,"managed_by":"gateway-v1","nodes":[
		{"id":"gw_aaaaaaaaaaaaaaaaaaaa","endpoint":"8.8.8.8:7443","identity":"device","peer":"node/identity.pem"},
		{"id":"gw_bbbbbbbbbbbbbbbbbbbb","endpoint":"9.9.9.9:7443","identity":"device","peer":"node/identity.pem"}],
		"adapters":[
		{"id":"primary","source_ipv4":"192.0.2.12","if_index":1073741825,"allow_nodes":["gw_aaaaaaaaaaaaaaaaaaaa"],"transport":"auto"},
		{"id":"backup","source_ipv4":"192.0.2.10","if_index":1073741824,"allow_nodes":["gw_bbbbbbbbbbbbbbbbbbbb"],"transport":"auto"}],
		"remote_exits":[
		{"id":"remote_gw_aaaaaaaaaaaaaaaaaaaa","node_id":"gw_aaaaaaaaaaaaaaaaaaaa","adapter_ids":["primary"],"target":"dual","bonding_mode":"latency","server_selection":"smart","fallback_ids":["gw_bbbbbbbbbbbbbbbbbbbb"]},
		{"id":"remote_gw_bbbbbbbbbbbbbbbbbbbb","node_id":"gw_bbbbbbbbbbbbbbbbbbbb","adapter_ids":["backup"],"target":"dual"}]}`
		checkSiblingRoute(t, root, plan, routing.Rule{MatchType: "domain", Value: "example.org", Outbound: "remote_gw_aaaaaaaaaaaaaaaaaaaa", RemoteTarget: "dual"})
	})
	for _, scope := range []string{"public", "dual"} {
		t.Run(scope, func(t *testing.T) {
			plan := strings.Replace(grant, "1.1.1.1:443", scope, 1)
			plan = strings.Replace(plan, `"allow_nodes"`, `"transport":"split","allow_nodes"`, 1)
			checkSiblingRoute(t, root, plan, routing.Rule{MatchType: "domain", Value: "example.org", Outbound: "remote_x", RemoteTarget: scope})
		})
	}
}

func checkSiblingRoute(t *testing.T, root, grant string, rule routing.Rule) {
	dir := filepath.Join(root, "multipath")
	path := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(path, []byte(grant), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, inv := testLinkPlan()
	inv[0].IfIndex = 1073741824
	cfg.RoutingRules = append(cfg.RoutingRules, rule)
	targets, slots, digest := mpcatalog.SnapshotWithSlots(root, inv)
	netPlan, err := compileWithTargets(cfg, inv, true, "Office", nil, targets)
	if err != nil || len(netPlan.remote) != 1 {
		t.Fatal("missing granted exit", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	netPlan.remoteDigest, netPlan.approvedSlots = digest, slots
	r, listeners, err := startTUNRoutes(ctx, path, netPlan, engineclient.RunMultipath)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	if len(listeners) != 1 || r.check() != nil {
		t.Fatal("missing listener")
	}
	snapshot := EngineSnapshot{Phase: "running"}
	status := engineStatusResult{Engine: engineState{State: "running"}, Tun: &tunStatus{State: "running"}}
	r.observe(&snapshot, status, false)
	if len(snapshot.GatewayPaths) != 1 {
		t.Fatal("missing private path stream")
	}
	p := snapshot.GatewayPaths[0]
	if p.ExitID != rule.Outbound || p.IfIndex != 1073741824 || p.State != "idle" || p.SampledAt.IsZero() || p.UpBPS+p.DownBPS != 0 {
		t.Fatal("listener must be idle before CONNECT", p)
	}
	if rule.Outbound != "remote_x" && (p.ServerID != "gw_bbbbbbbbbbbbbbbbbbbb" || slots[rule.Outbound] != "01") {
		t.Fatal("approval lost before reaching Core", p, slots)
	}
	deadline := time.Now().Add(4 * time.Second)
	for !snapshot.GatewayPaths[0].SampledAt.After(p.SampledAt) {
		if time.Now().After(deadline) {
			t.Fatal("monitor did not publish another sample")
		}
		time.Sleep(25 * time.Millisecond)
		r.observe(&snapshot, status, false)
	}
	status.Tun = nil
	r.observe(&snapshot, status, false)
	if len(snapshot.GatewayPaths) != 0 {
		t.Fatal("stopped TUN retained path samples")
	}
	addr := listeners[rule.Outbound].Address
	r.close()
	if c, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
		c.Close()
		t.Fatal("listener survived")
	}
	if err := os.WriteFile(path, []byte(grant+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if g, _, err := startTUNRoutes(ctx, path, netPlan, engineclient.RunMultipath); err == nil {
		g.close()
		t.Fatal("accepted stale grant digest")
	}
}
