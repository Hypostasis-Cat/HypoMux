package remoteclient

import (
	"crypto/sha256"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
)

func TestDesktopMultiGatewayExample(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/architecture/multipath/plan.multi.example.json")
	if err != nil {
		t.Fatal(err)
	}
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil || len(p.Nodes) != 2 || len(p.Exits) != 2 {
		t.Fatal("expected two example gateways and two exits", err)
	}
	// The shipped documentation addresses are intentionally unusable.
	// Supply public labels for validation only. No connection is opened.
	root := t.TempDir()
	for i, name := range []string{"east", "west"} {
		p.Nodes[i].Endpoint = netip.MustParseAddrPort([]string{"1.1.1.1:7443", "8.8.8.8:7443"}[i])
		for _, dir := range []string{name, "device-" + name} {
			if _, err := identity.GenerateGateway(filepath.Join(root, dir), dir == name); err != nil {
				t.Fatal(err)
			}
		}
	}
	raw, err = json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "plan.json")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"remote_east", "remote_west"} {
		e, err := LoadDesktopRoute(file, id, netip.AddrPort{}, sha256.Sum256(raw))
		if err != nil || e.Node != p.Nodes[i].Endpoint || !e.DualStack || len(e.Sources) != 2 ||
			!slices.Equal(e.Transports, []string{Split, Split}) {
			t.Fatalf("%s: unexpected gateway, grant or interfaces: %v", id, err)
		}
	}
}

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

func TestDesktopAndCLILoadTransportPerExitSlot(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "plan.json")
	for _, dir := range []string{"device", "node"} {
		if _, err := identity.Generate(filepath.Join(base, dir), dir == "node"); err != nil {
			t.Fatal(err)
		}
	}
	p := testPlan()
	p.Nodes[0].Endpoint = netip.MustParseAddrPort("8.8.8.8:7443")
	p.Nodes[0].Identity, p.Nodes[0].Peer = "device", "node/identity.pem"
	target := netip.MustParseAddrPort("1.1.1.1:443")
	p.Exits[2].Target = target.String()
	p.Exits[2].Adapters = []string{"wifi", "ethernet"}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	check := func(e Exit, err error) {
		t.Helper()
		if err != nil || !slices.Equal(e.Transports, []string{"tcp", "auto"}) || e.Sources[0].Index != 10 || e.Sources[1].Index != 7 || e.choices == nil {
			t.Fatal("wrong slot transports", e.Transports, err)
		}
	}
	check(LoadDesktopExit(file, "remote_bond", target))
	check(LoadDesktopRoute(file, "remote_bond", target, sha256.Sum256(raw)))
	check(LoadExit(file, "remote_bond", target))
}
