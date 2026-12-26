package remoteclient

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
)

func TestDesktopExitRequiresRootedPair(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "plan.json")
	for _, d := range []string{"device", "node"} {
		if _, err := identity.Generate(filepath.Join(base, d), d == "node"); err != nil {
			t.Fatal(err)
		}
	}
	p := testPlan()
	target := netip.MustParseAddrPort("192.0.2.1:7443")
	load := func(dir, peer string) error {
		t.Helper()
		p.Nodes[0].Identity, p.Nodes[0].Peer = dir, peer
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, b, 0600); err != nil {
			t.Fatal(err)
		}
		_, err = LoadDesktopExit(file, "remote_bond", target)
		return err
	}
	const peer = "node/identity.pem"
	if err := load("device", peer); err != nil {
		t.Fatal("paired profile", err)
	}
	for _, invalid := range []string{
		filepath.Join(base, "device"), "node/../device", "../device", "D:device", "C:/device", `\\server\device`, "//server/device",
	} {
		if load(invalid, peer) == nil {
			t.Error("unsafe identity", invalid)
		}
	}
	for _, invalid := range []string{filepath.Join(base, peer), "device/../" + peer, "../" + peer, "C:/" + peer, "//server/" + peer} {
		if load("device", invalid) == nil {
			t.Error("unsafe peer", invalid)
		}
	}
	// Explicit absolute paths remain supported by the separate CLI.
	if load(filepath.Join(base, "device"), filepath.Join(base, peer)) == nil {
		t.Fatal("absolute desktop pair")
	}
	if _, err := LoadExit(file, "remote_bond", target); err != nil {
		t.Fatal("absolute CLI pair", err)
	}
	if err := os.Symlink("device", filepath.Join(base, "alias")); err == nil {
		if load("alias", peer) == nil {
			t.Error("linked identity directory")
		}
	}
}
