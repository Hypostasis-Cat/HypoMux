//go:build multipathintegration

package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Cross the uint32 boundary in one download, with no disk payload, WAN
// traffic or application retries. Both paths run through real TCP/TLS.
func TestGatewaySingleFlowOver4GiB(t *testing.T) {
	testGatewayLargeFlow(t, false)
}

func TestDualGatewayIPv6Over4GiB(t *testing.T) {
	testGatewayLargeFlow(t, true)
}

func testGatewayLargeFlow(t *testing.T, dual bool) {
	const size = 4<<30 + 32771
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	deadline, _ := ctx.Deadline()
	client, node := gatewayTestIdentities(t)
	loop := netip.MustParseAddrPort("127.0.0.1:0")
	listen := func(network string, local netip.AddrPort) *net.TCPListener {
		l, err := net.ListenTCP(network, net.TCPAddrFromAddrPort(local))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		l.SetDeadline(deadline)
		return l
	}
	target := netip.MustParseAddrPort("1.1.1.1:443")
	egress, bind := "tcp4", loop
	if dual {
		egress, bind = "tcp6", netip.MustParseAddrPort("[::1]:0")
		target = netip.MustParseAddrPort("[2400:3200::1]:443")
	}
	proxy, origin := listen("tcp4", loop), listen(egress, bind)
	type result struct {
		stats flow.Stats
		err   error
	}
	serverDone, clientDone := make(chan result, 1), make(chan result, 1)
	s, err := Listen(Config{
		Listen: loop, Identity: node, Transport: carrier.TCP, Dynamic: true, DualStack: dual,
		PublicIP: netip.MustParseAddr("9.9.9.9"), Options: flow.Options{Selection: flow.Adaptive},
		Result: func(stats flow.Stats, err error) { serverDone <- result{stats, err} },
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s.dialTCP = func(ctx context.Context, network, address string) (net.Conn, error) {
		if calls.Add(1) != 1 || network != egress || address != target.String() {
			return nil, errors.New("unexpected origin dial")
		}
		return (&net.Dialer{}).DialContext(ctx, network, origin.Addr().String())
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	exit := remoteclient.Exit{
		Node: s.Addr(), Identity: client, Public: true, DualStack: dual,
		Sources:    []carrier.Source{{IP: loop.Addr()}, {IP: loop.Addr()}},
		Transports: []string{remoteclient.Split, remoteclient.Split},
	}
	auth := remoteclient.NewCredentials()
	go func() {
		c, err := proxy.AcceptTCP()
		var stats flow.Stats
		if err == nil {
			stats, err = exit.ServeSOCKS(ctx, c, auth)
		}
		clientDone <- result{stats, err}
	}()
	app, err := remoteclient.DialSOCKS(ctx, proxy.Addr().(*net.TCPAddr).AddrPort(), target, auth)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	app.SetDeadline(deadline)
	peer, err := origin.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(deadline)
	if err := app.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	want, got := sha256.New(), sha256.New()
	written := make(chan error, 1)
	go func() {
		stream := rand.NewChaCha8([32]byte{1})
		_, err := io.CopyN(io.MultiWriter(peer, want), stream, size)
		written <- errors.Join(err, peer.CloseWrite())
	}()
	n, err := io.Copy(got, app)
	if err != nil || n != size {
		t.Fatalf("received %d/%d: %v", n, size, err)
	}
	if err := <-written; err != nil || !bytes.Equal(want.Sum(nil), got.Sum(nil)) {
		t.Fatalf("download checksum mismatch or writer failure: %v", err)
	}
	wait := func(ch chan result) flow.Stats {
		t.Helper()
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatal(r.err)
			}
			return r.stats
		case <-time.After(12 * time.Second):
			t.Fatal("flow did not finish")
			return flow.Stats{}
		}
	}
	c, r := wait(clientDone), wait(serverDone)
	if calls.Load() != 1 || c.ID == "" || c.ID != r.ID || r.Sent != size || c.Received != size ||
		s.cfg.Options.Budget.Used() != size || s.cfg.Options.Budget.Exhausted() ||
		len(r.Paths) != 2 || len(c.Paths) != 2 || r.Paths[0].Delivered+r.Paths[1].Delivered != size {
		t.Fatalf("dials=%d, client=%+v, gateway=%+v", calls.Load(), c, r)
	}
	for i, path := range r.Paths {
		if path.Delivered == 0 || path.Delivered != c.Paths[i].Received {
			t.Fatal("delivery attribution", r.Paths, c.Paths)
		}
	}
	t.Logf("bytes=%d sha256=%x origin_dials=%d path_bytes=%d,%d", n, got.Sum(nil), calls.Load(), r.Paths[0].Delivered, r.Paths[1].Delivered)
}
