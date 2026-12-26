//go:build windows && multipathintegration

package services

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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
	path := filepath.Join(dir, "plan.json")
	if err := os.WriteFile(path, []byte(grant), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, inv := testLinkPlan()
	inv[0].IfIndex = 1073741824
	cfg.RoutingRules = append(cfg.RoutingRules, routing.Rule{MatchType: "ip", Value: "1.1.1.1", Outbound: "remote_x"})
	targets, digest := mpcatalog.Snapshot(root, inv)
	netPlan, err := compileWithTargets(cfg, inv, true, "Office", nil, targets)
	if err != nil || len(netPlan.remote) != 1 {
		t.Fatal("missing granted exit", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	r, listeners, err := startTUNRoutes(ctx, path, digest, netPlan.remote, engineclient.RunMultipath)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	if len(listeners) != 1 || r.check() != nil {
		t.Fatal("missing listener")
	}
	addr := listeners["remote_x"].Address
	r.close()
	if c, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
		c.Close()
		t.Fatal("listener survived")
	}
	if err := os.WriteFile(path, []byte(grant+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if g, _, err := startTUNRoutes(ctx, path, digest, netPlan.remote, engineclient.RunMultipath); err == nil {
		g.close()
		t.Fatal("accepted stale grant digest")
	}
}
