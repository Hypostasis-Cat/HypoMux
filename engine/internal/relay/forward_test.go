package relay

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Exercise the public fixed-origin checks and budget on a real paired
// two-path session. Only the last TCP dial is substituted, before Serve.
// The client, node and synthetic origin use separate loopback sockets.
func TestForwardPairedOrigin(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	dir := t.TempDir()
	device, node := filepath.Join(dir, "device"), filepath.Join(dir, "node")
	if _, err := identity.Generate(device, false); err != nil {
		t.Fatal(err)
	}
	if _, err := identity.Generate(node, true); err != nil {
		t.Fatal(err)
	}
	client, err := identity.Load(device, filepath.Join(node, identity.Certificate), false)
	if err != nil {
		t.Fatal(err)
	}
	server, err := identity.Load(node, filepath.Join(device, identity.Certificate), true)
	if err != nil {
		t.Fatal(err)
	}
	loop := netip.MustParseAddrPort("127.0.0.1:0")
	listen := func() *net.TCPListener {
		l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(loop))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		l.SetDeadline(deadline)
		return l
	}
	origin, proxy := listen(), listen()
	service := netip.MustParseAddrPort("1.1.1.1:443")
	up, down := make([]byte, 32<<10), make([]byte, 128<<10)
	rand.Read(up)
	rand.Read(down)
	budget := flow.NewBudget(uint64(len(up) + len(down)))
	limit := flow.NewLimit(8000)
	type outcome struct {
		stats flow.Stats
		err   error
	}
	results := make(chan outcome, 4)
	s, err := Listen(Config{
		Listen: loop, Identity: server, PublicIP: netip.MustParseAddr("9.9.9.9"), Service: service, Target: service,
		Options: flow.Options{Selection: flow.Adaptive, Budget: budget, ReadLimit: limit, WriteLimit: limit},
		Result:  func(stats flow.Stats, err error) { results <- outcome{stats, err} },
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s.dialTCP = func(ctx context.Context, network, address string) (net.Conn, error) {
		if calls.Add(1) != 1 || network != "tcp4" || address != service.String() {
			return nil, errors.New("unexpected origin dial")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp4", origin.Addr().String())
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	var clients sync.WaitGroup
	defer func() {
		cancel()
		proxy.Close()
		clients.Wait()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	auth := remoteclient.NewCredentials()
	connect := func(dst netip.AddrPort) (*net.TCPConn, error) {
		exit := remoteclient.Exit{Node: s.Addr(), Identity: client, Service: dst,
			Sources: []carrier.Source{{IP: loop.Addr()}, {IP: loop.Addr()}}}
		clients.Go(func() {
			if c, err := proxy.AcceptTCP(); err == nil {
				_, _ = exit.ServeSOCKS(ctx, c, auth)
			}
		})
		return remoteclient.DialSOCKS(ctx, proxy.Addr().(*net.TCPAddr).AddrPort(), dst, auth)
	}
	// A client with a valid certificate can still request the wrong port.
	if c, err := connect(netip.AddrPortFrom(service.Addr(), 8443)); c != nil || !errors.Is(err, remoteclient.ErrRefused) || calls.Load() != 0 {
		t.Fatal("unapproved origin reached TCP", err)
	}
	c, err := connect(service)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(deadline)
	peer, err := origin.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	peer.SetDeadline(deadline)
	transfer := func(src, dst *net.TCPConn, want []byte) {
		t.Helper()
		written := make(chan error, 1)
		go func() {
			_, err := src.Write(want)
			written <- errors.Join(err, src.CloseWrite())
		}()
		got, err := io.ReadAll(dst)
		if err := errors.Join(err, <-written); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("forwarded %d/%d bytes: %v", len(got), len(want), err)
		}
	}
	transfer(c, peer, up)
	transfer(peer, c, down)
	select {
	case r := <-results:
		if r.err != nil || r.stats.Received != uint64(len(up)) || r.stats.Sent != uint64(len(down)) ||
			len(r.stats.Paths) != 2 || r.stats.Adaptive == nil || !budget.Exhausted() {
			t.Fatalf("wrong forwarding totals: %+v, %v", r.stats, r.err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if c, err := connect(service); c != nil || !errors.Is(err, remoteclient.ErrRefused) || calls.Load() != 1 {
		t.Fatal("exhausted node accepted another origin dial", err)
	}
}
