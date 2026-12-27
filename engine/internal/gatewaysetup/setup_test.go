package gatewaysetup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func fixture(t *testing.T) request {
	t.Helper()
	dir := t.TempDir()
	server := filepath.Join(dir, "node")
	if _, err := identity.GenerateGateway(server, true); err != nil {
		t.Fatal(err)
	}
	cert, err := os.ReadFile(filepath.Join(server, identity.Certificate))
	if err != nil {
		t.Fatal(err)
	}
	return request{Action: "identity", PlanPath: filepath.Join(dir, "multipath", "plan.json"),
		Profile: &profile{Version: 1, Endpoint: "8.8.8.8:7443", Target: "1.1.1.1:443", Certificate: string(cert)}}
}

func localProbe(_ context.Context, src carrier.Source, _ netip.AddrPort, _ *tls.Config, mode string, _ netip.AddrPort) (remoteclient.ProbeResult, error) {
	if src.Index == 4 {
		return remoteclient.ProbeResult{}, errors.New("offline")
	}
	if mode == "auto" {
		mode = "quic"
	}
	return remoteclient.ProbeResult{Transport: mode, RTTMS: 2, Kbps: 100}, nil
}

func TestPairSaveAndReload(t *testing.T) {
	q := fixture(t)
	use := func() reply { return run(t.Context(), q, localProbe) }
	read := func() reply { return run(t.Context(), request{Action: "inspect", PlanPath: q.PlanPath}, nil) }
	if read().Revision != "empty" {
		t.Fatal(read())
	}
	r := use()
	if r.State != "ok" {
		t.Fatal("prepare", r)
	}
	device, err := base64.StdEncoding.DecodeString(r.Device)
	if err != nil || identity.ValidatePeer(device, false) != nil || use().Device != r.Device {
		t.Fatal("unexpected device identity")
	}
	if read().Revision != "empty" {
		t.Fatal("created plan before save")
	}
	q.Action = "verify"
	q.Adapters = []adapter{{1, netip.MustParseAddr("10.1.0.2"), "auto"}, {4, netip.MustParseAddr("10.2.0.2"), "tcp"}}
	if r := use(); r.State != "ok" || len(r.Paths) != 2 || r.Paths[1].Transport != "" {
		t.Fatal(r)
	}
	q.Action = "save"
	q.Revision = "empty"
	if r := use(); r.Error != "unreachable" || read().Revision != "empty" {
		t.Fatal(r)
	}
	q.Adapters[1].Index = 2
	first := use()
	if first.State != "ok" || read().Revision != first.Revision || read().Exit != first.Exit {
		t.Fatal(first, read())
	}
	if use().Error != "conflict" {
		t.Fatal("allowed stale save")
	}
	q.Revision = first.Revision
	q.Adapters[0].Transport = "quic"
	latest := use()
	if latest.State != "ok" || latest.Revision == first.Revision || read().Adapters[0].Transport != "quic" {
		t.Fatal(latest)
	}
	data, err := os.ReadFile(q.PlanPath)
	if err != nil || bytes.Contains(data, []byte("PRIVATE KEY")) {
		t.Fatal("invalid plan", err)
	}
	if _, err = remoteclient.LoadDesktopRoute(q.PlanPath, latest.Exit, netip.MustParseAddrPort(q.Profile.Target), sha256.Sum256(data)); err != nil {
		t.Fatal(err)
	}
}

func TestProtectCustomPlanAndRejectPrivateInput(t *testing.T) {
	q := fixture(t)
	if r := run(t.Context(), q, nil); r.State != "ok" {
		t.Fatal(r)
	}
	custom := []byte(`{"version":1,"nodes":[]}`)
	if err := os.WriteFile(q.PlanPath, custom, 0600); err != nil {
		t.Fatal(err)
	}
	q.Action = "save"
	q.Revision = revision(custom)
	q.Adapters = []adapter{{1, netip.MustParseAddr("10.1.0.2"), "auto"}}
	if r := run(t.Context(), q, nil); r.Error != "conflict" {
		t.Fatal(r)
	}
	q.Profile.Certificate += "-----BEGIN PRIVATE KEY-----"
	data, _ := json.Marshal(q)
	for _, input := range [][]byte{data, append([]byte(`{"action":"inspect",`), data[1:]...)} {
		var out bytes.Buffer
		Run(t.Context(), bytes.NewReader(input), &out)
		var r reply
		if json.Unmarshal(out.Bytes(), &r) != nil || r.State != "error" || bytes.Contains(out.Bytes(), []byte("PRIVATE")) {
			t.Fatal("unsafe response")
		}
	}
	if data, err := os.ReadFile(q.PlanPath); err != nil || !bytes.Equal(custom, data) {
		t.Fatal("custom plan overwritten")
	}
}

func TestExplicitPublicProfile(t *testing.T) {
	testDynamicProfile(t, 2, remoteclient.PublicGrant)
}

func TestExplicitDualProfile(t *testing.T) {
	testDynamicProfile(t, 3, remoteclient.DualGrant)
}

func testDynamicProfile(t *testing.T, version int, grant string) {
	q := fixture(t)
	fixedID := q.Profile.id()
	q.Profile.Target = grant
	if r := run(t.Context(), q, nil); r.Error != "profile" {
		t.Fatal("v1 gained public scope", r)
	}
	q.Profile.Version = 5 - version
	if r := run(t.Context(), q, nil); r.Error != "profile" {
		t.Fatal("wrong profile version accepted", r)
	}
	q.Profile.Version = version
	other := *q.Profile
	other.Version, other.Target = 2, remoteclient.PublicGrant
	if q.Profile.id() == fixedID || version == 3 && q.Profile.id() == other.id() || run(t.Context(), q, nil).State != "ok" {
		t.Fatal("public profile must use a distinct identity")
	}
	q.Action, q.Revision = "save", "empty"
	q.Adapters = []adapter{{1, netip.MustParseAddr("10.1.0.2"), "split"}}
	probe := func(_ context.Context, _ carrier.Source, _ netip.AddrPort, _ *tls.Config, mode string, service netip.AddrPort) (remoteclient.ProbeResult, error) {
		want := netip.AddrPort{}
		if version == 3 {
			want = remoteclient.DualProbe()
		}
		if service != want || mode != remoteclient.Split {
			t.Error("wrong public probe", mode, service)
		}
		return remoteclient.ProbeResult{Transport: "tcp", QUICReady: true}, nil
	}
	saved := run(t.Context(), q, probe)
	if saved.State != "ok" || len(saved.Paths) != 1 || !saved.Paths[0].QUICReady {
		t.Fatal(saved)
	}
	loaded := run(t.Context(), request{Action: "inspect", PlanPath: q.PlanPath}, nil)
	if loaded.Profile == nil || *loaded.Profile != *q.Profile || loaded.Exit != saved.Exit || loaded.Adapters[0].Transport != "split" {
		t.Fatal(loaded)
	}
	raw, err := os.ReadFile(q.PlanPath)
	if err != nil {
		t.Fatal(err)
	}
	e, err := remoteclient.LoadDesktopRoute(q.PlanPath, saved.Exit, netip.AddrPort{}, sha256.Sum256(raw))
	if err != nil || !e.Public || e.DualStack != (version == 3) || e.Service.IsValid() {
		t.Fatal("invalid public grant", err)
	}
	if _, err := remoteclient.LoadDesktopExit(q.PlanPath, saved.Exit, netip.AddrPort{}); err == nil {
		t.Error("temporary proxy inherited the dynamic grant")
	}
	q.Profile.Target = "1.1.1.1:443"
	if r := run(t.Context(), q, nil); r.Error != "profile" {
		t.Fatal("dynamic profile accepted a fixed grant", r)
	}
}
