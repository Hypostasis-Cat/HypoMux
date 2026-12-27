package mpdesktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func TestPlanDigestOnlyForManagedRoutes(t *testing.T) {
	const digest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	req := map[string]string{"mode": "route", "scheduler": "adaptive", "exit_id": "remote_a", "plan_path": "plan.json", "target": "1.1.1.1:443"}
	check := func(want bool) {
		t.Helper()
		b, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := parse(b); ok != want {
			t.Fatalf("mode %s digest %q: accepted = %v", req["mode"], req["plan_sha256"], ok)
		}
	}
	check(false)
	for _, v := range []string{"", digest[1:], digest + "0", strings.ToUpper(digest), "x" + digest[1:]} {
		req["plan_sha256"] = v
		check(false)
	}
	req["plan_sha256"] = digest
	check(true)
	req["monitor"] = "paths_v2"
	check(false)
	req["monitor"] = "paths_v1"
	check(true)
	req["approved_slots"] = "01"
	check(false)
	req["target"] = "dual"
	check(true)
	for _, bad := range []string{"", "01A", "01111", " 1", "@a"} {
		req["approved_slots"] = bad
		check(false)
	}
	delete(req, "approved_slots")
	req["mode"] = "proxy"
	check(false)
	delete(req, "plan_sha256")
	check(false)
	delete(req, "monitor")
	req["plan_sha256"] = digest
	delete(req, "target")
	req["mode"] = "paired"
	check(false)
	delete(req, "plan_path")
	delete(req, "exit_id")
	for _, mode := range []string{"shared", "independent"} {
		req["mode"] = mode
		check(false)
	}
}

func planDigest(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func TestRouteLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parent, stop := context.WithCancel(t.Context())
		defer stop()
		route, cancelRoute := sessionContext(parent, "route")
		defer cancelRoute()
		proxy, cancelProxy := sessionContext(parent, "proxy")
		defer cancelProxy()
		time.Sleep(11 * time.Minute)
		if route.Err() != nil || proxy.Err() != context.DeadlineExceeded {
			t.Fatal("incorrect managed and temporary lifetimes")
		}
		stop()
		if route.Err() != context.Canceled {
			t.Fatal("route outlived its owner")
		}
	})
}

func TestRouteRequiresExactGrant(t *testing.T) {
	// Exercise the real policy and listener with no routable adapter.
	// No CONNECT is sent in this test, including the authorized case.
	dir := pair(t)
	const addr = "1.1.1.1:443"
	p := remoteclient.Plan{Version: 1,
		Nodes:    []remoteclient.Node{{ID: "server", Endpoint: netip.MustParseAddrPort("8.8.8.8:7443"), Identity: "device", Peer: "node/identity.pem"}},
		Adapters: []remoteclient.Adapter{{ID: "a", Index: 1 << 30, Source: netip.MustParseAddr("192.0.2.20"), Nodes: []string{"server"}}},
		Exits: []remoteclient.Binding{
			{ID: "remote_a", Node: "server", Adapters: []string{"a"}},
			{ID: "remote_other", Node: "server", Adapters: []string{"a"}, Target: addr},
		},
	}
	req := map[string]string{"mode": "route", "scheduler": "adaptive", "exit_id": "remote_a"}
	for _, tc := range []struct{ grant, target, scheduler, code string }{
		{"", addr, "adaptive", "target"},
		{"", "public", "adaptive", "target"},
		{addr, "public", "adaptive", "target"},
		{"public", addr, "adaptive", "target"},
		{"public", "PUBLIC", "adaptive", "target"},
		{addr, addr, "eta", "invalid_request"},
		{addr, "1.1.1.1:8443", "adaptive", "target"},
		{addr, "1.1.1.1:00443", "adaptive", "target"},
		{addr, "8.8.4.4:443", "adaptive", "target"},
		{"8.8.8.8:443", "8.8.8.8:443", "adaptive", "target"},
		{"10.0.0.1:443", "10.0.0.1:443", "adaptive", "target"},
		{mpbench.Service.String(), mpbench.Service.String(), "adaptive", "target"},
		{addr, "bench", "adaptive", "target"},
	} {
		p.Exits[0].Target = tc.grant
		req["plan_path"], req["target"], req["scheduler"] = savePlan(t, dir, p), tc.target, tc.scheduler
		req["plan_sha256"] = planDigest(t, req["plan_path"])
		s := launch(t, req)
		if r := s.read(t); r.State != "error" || r.Error != tc.code || r.Proxy != nil {
			t.Fatalf("grant %q target %q: unexpected %q/%q", tc.grant, tc.target, r.State, r.Error)
		}
		s.wait(t, false)
	}
	p.Exits[0].Target = addr
	req["plan_path"], req["target"], req["scheduler"] = savePlan(t, dir, p), addr, "adaptive"
	req["plan_sha256"] = planDigest(t, req["plan_path"])
	// Changing the chosen interface after authorization leaves a valid
	// plan and identical exit/target, but must never start a listener.
	p.Adapters[0].Index++
	savePlan(t, dir, p)
	s := launch(t, req)
	if r := s.read(t); r.State != "error" || r.Error != "plan" || r.Proxy != nil {
		t.Fatal("accepted a substituted plan")
	}
	s.wait(t, false)
	req["plan_sha256"] = planDigest(t, req["plan_path"])
	verifyLiveListener(t, launch(t, req))
	p.Exits[0].Target = "public"
	p.Adapters[0].Transport = remoteclient.Split
	p.Exits = p.Exits[:1]
	req["plan_path"], req["target"] = savePlan(t, dir, p), "public"
	req["plan_sha256"] = planDigest(t, req["plan_path"])
	verifyLiveListener(t, launch(t, req))
}

// The synthetic service is wired only in this test. The shipping command
// above explicitly rejects this address even with a matching plan grant.
func TestRouteListenerEncryptedLoopback(t *testing.T) {
	const up, down = 32 << 10, 128 << 10
	dir, endpoint, target := benchNode(t, up+down)
	path := savePlan(t, dir, remoteclient.Plan{Version: 1,
		Nodes: []remoteclient.Node{{ID: "lab", Endpoint: endpoint, Identity: "device", Peer: "node/identity.pem"}},
		Adapters: []remoteclient.Adapter{
			{ID: "a", Source: mpbench.Loopback().Addr(), Nodes: []string{"lab"}},
			{ID: "b", Source: mpbench.Loopback().Addr(), Nodes: []string{"lab"}},
		},
		Exits: []remoteclient.Binding{{ID: "remote_test", Node: "lab", Adapters: []string{"a", "b"}}},
	})
	exit, err := remoteclient.LoadDesktopExit(path, "remote_test", mpbench.Service)
	if err != nil {
		t.Fatal(err)
	}
	exit.Options.Selection = flow.Adaptive
	exit.Options.Live = new(flow.Monitor)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	out, write := io.Pipe()
	defer out.Close()
	stopReader := context.AfterFunc(ctx, func() { out.Close() })
	defer stopReader()
	done := make(chan int, 1)
	verified := make(chan flow.Stats, 1)
	go func() {
		code := listen(ctx, json.NewEncoder(write), exit, func(ctx context.Context, c *net.TCPConn, auth remoteclient.Credentials) {
			stats, err := exit.ServeSOCKS(ctx, c, auth)
			if err == nil {
				verified <- stats
			}
		})
		write.Close()
		done <- code
	}()
	var ready response
	decoder := json.NewDecoder(out)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&ready) != nil || ready.State != "listening" || ready.Proxy == nil {
		t.Fatal("missing listener")
	}
	var live struct {
		Paths []flow.PathSample `json:"paths"`
	}
	if err := decoder.Decode(&live); err != nil || len(live.Paths) != 2 || live.Paths[0].State != "idle" || live.Paths[1].State != "idle" {
		t.Fatal("missing initial path sample", err, live.Paths)
	}
	addr := netip.MustParseAddrPort(ready.Proxy.Address)
	auth := remoteclient.Credentials{User: ready.Proxy.User, Password: ready.Proxy.Password}
	if c, err := remoteclient.DialSOCKS(ctx, addr, mpbench.Service, remoteclient.NewCredentials()); err == nil {
		c.Close()
		t.Fatal("wrong credentials accepted")
	}
	if c, err := remoteclient.DialSOCKS(ctx, addr, netip.MustParseAddrPort("192.0.2.2:7443"), auth); err == nil {
		c.Close()
		t.Fatal("wrong service accepted")
	}
	if target.Count() != 0 {
		t.Fatal("unauthorized request reached target")
	}
	c, err := remoteclient.DialSOCKS(ctx, addr, mpbench.Service, auth)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r, err := mpbench.Application(ctx, c, mpbench.Request{Up: up, Down: down})
	if err != nil || r.Accept != 1 || r.Upload == nil || r.Download == nil || target.Count() != 1 || target.Reserved() != up+down {
		t.Fatal("synthetic transfer", err)
	}
	select {
	case s := <-verified:
		if s.Adaptive == nil || len(s.Paths) != 2 || s.Sent != up+52 || s.Received != down+112 {
			t.Fatal("two-path encrypted accounting mismatch")
		}
	case <-ctx.Done():
		t.Fatal("missing transport result")
	}
	// The flow may have finished within a single sample. Both directions
	// must be visible over the private pipe even after all tracks retired.
	var upload, download uint64
	for upload == 0 || download == 0 {
		if err := decoder.Decode(&live); err != nil || len(live.Paths) != 2 {
			t.Fatal("missing path activity", err)
		}
		for _, p := range live.Paths {
			upload += p.UpBPS
			download += p.DownBPS
		}
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatal("listener failed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("listener did not stop")
	}
}
