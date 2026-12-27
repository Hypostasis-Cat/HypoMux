package relay

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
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

func TestForwardPairedOrigin(t *testing.T)  { exerciseGatewayTCP(t, false, false) }
func TestForwardPublicOrigins(t *testing.T) { exerciseGatewayTCP(t, true, false) }
func TestForwardDualOrigins(t *testing.T)   { exerciseGatewayTCP(t, true, true) }

// A public auto connection must not wait for an unreachable first interface.
// Both slots lose TLS and slot 0 also silently drops its QUIC probes. Only
// slot 1 can obtain the ticket. The synthetic target never leaves loopback.
func TestPublicAutoStartsOnSecondInterface(t *testing.T) {
	client, server := gatewayTestIdentities(t)
	server.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if _, tcp := hello.Conn.LocalAddr().(*net.TCPAddr); tcp {
			return nil, errors.New("TCP disabled")
		}
		return nil, nil
	}
	origin, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(udpLoop))
	if err != nil {
		t.Fatal(err)
	}
	defer origin.Close()
	s, err := Listen(Config{Listen: udpLoop, Dynamic: true, DualStack: true, PublicIP: udpNode, Identity: server, Transport: carrier.Auto})
	if err != nil {
		t.Fatal(err)
	}
	var dials atomic.Int32
	s.dialTCP = func(ctx context.Context, network, address string) (net.Conn, error) {
		if dials.Add(1) != 1 || network != "tcp4" || address != udpOne.String() {
			return nil, errors.New("unexpected origin dial")
		}
		return (&net.Dialer{}).DialContext(ctx, network, origin.Addr().String())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	exit := remoteclient.Exit{
		Node: s.Addr(), Service: udpOne, Identity: client, Public: true, DualStack: true,
		Sources:    []carrier.Source{{IP: udpLoop.Addr()}, {IP: udpLoop.Addr()}},
		Transports: []string{carrier.Auto, carrier.Auto},
	}
	var blocked atomic.Bool
	blocked.Store(true)
	exit.Wrap[0] = func(pc net.PacketConn) net.PacketConn { return &udpBlackhole{pc, &blocked} }
	l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(udpLoop))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	app, err := net.DialTCP("tcp4", nil, l.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	socket, err := l.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	ready := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := exit.Bridge(ctx, socket, func() error { close(ready); return nil })
		result <- err
	}()
	select {
	case <-ready:
	case err := <-result:
		t.Fatal("bridge failed before OPEN_OK", err)
	case <-time.After(2 * time.Second):
		t.Fatal("healthy second path waited for first probe deadline")
	}
	peer, err := origin.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	deadline, _ := ctx.Deadline()
	peer.SetDeadline(deadline)
	app.SetDeadline(deadline)
	for _, pair := range [][2]*net.TCPConn{{app, peer}, {peer, app}} {
		if _, err := pair[0].Write([]byte("live")); err != nil {
			t.Fatal(err)
		}
		if err := pair[0].CloseWrite(); err != nil {
			t.Fatal(err)
		}
		if data, err := io.ReadAll(pair[1]); err != nil || string(data) != "live" {
			t.Fatal("payload or half-close", err)
		}
	}
	if err := <-result; err != nil || dials.Load() != 1 {
		t.Fatal("unexpected bridge completion", err, dials.Load())
	}
}

func gatewayTestIdentities(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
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
	return client, server
}

// Exercise all authorization modes on real paired two-path sessions.
// Only the last TCP dial is substituted, before Serve.
// The client, node and synthetic origin use separate loopback sockets.
func exerciseGatewayTCP(t *testing.T, dynamic, dual bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	client, server := gatewayTestIdentities(t)
	loop := netip.MustParseAddrPort("127.0.0.1:0")
	listen := func(v6 bool) *net.TCPListener {
		addr, network := loop, "tcp4"
		if v6 {
			addr, network = netip.MustParseAddrPort("[::1]:0"), "tcp6"
		}
		l, err := net.ListenTCP(network, net.TCPAddrFromAddrPort(addr))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		l.SetDeadline(deadline)
		return l
	}
	proxy := listen(false)
	service := netip.MustParseAddrPort("1.1.1.1:443")
	destinations := []netip.AddrPort{service}
	rejected := netip.AddrPortFrom(service.Addr(), 8443)
	if dynamic {
		destinations = append(destinations, netip.MustParseAddrPort("8.8.8.8:443"), netip.MustParseAddrPort("1.0.0.1:8443"))
		rejected = netip.MustParseAddrPort("169.254.169.254:80")
	}
	if dual {
		destinations = append(destinations, netip.MustParseAddrPort("[2400:3200::1]:443"))
	}
	origins := make(map[string]*net.TCPListener)
	for _, dst := range destinations {
		origins[dst.String()] = listen(dst.Addr().Is6())
	}
	up, down := make([]byte, 32<<10), make([]byte, 128<<10)
	rand.Read(up)
	rand.Read(down)
	budget := flow.NewBudget(uint64(len(up)+len(down)) * uint64(len(destinations)))
	limit := flow.NewLimit(8000)
	type outcome struct {
		stats flow.Stats
		err   error
	}
	results := make(chan outcome, 4)
	cfg := Config{
		Listen: loop, Identity: server, Transport: carrier.Auto, PublicIP: netip.MustParseAddr("9.9.9.9"), Service: service, Target: service,
		Options: flow.Options{Selection: flow.Adaptive, Budget: budget, ReadLimit: limit, WriteLimit: limit},
		Result:  func(stats flow.Stats, err error) { results <- outcome{stats, err} },
	}
	if dynamic {
		cfg.Dynamic, cfg.DualStack = true, dual
		cfg.Target, cfg.Service = netip.AddrPort{}, netip.AddrPort{}
	}
	s, err := Listen(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	s.dialTCP = func(ctx context.Context, network, address string) (net.Conn, error) {
		index := calls.Add(1) - 1
		if int(index) >= len(destinations) || address != destinations[index].String() {
			return nil, errors.New("unexpected origin dial")
		}
		want := "tcp4"
		if destinations[index].Addr().Is6() {
			want = "tcp6"
		}
		if network != want {
			return nil, errors.New("wrong origin family")
		}
		return (&net.Dialer{}).DialContext(ctx, network, origins[address].Addr().String())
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
	if dynamic && (s.cfg.Lifetime != 0 || s.cfg.MaxSessions != DefaultSessions || s.cfg.Options.IdleTimeout != DefaultIdle) {
		t.Fatal("unexpected persistent defaults")
	}
	probeTarget, wrongGrant := cfg.Service, netip.AddrPort{}
	if dual {
		probeTarget = remoteclient.DualProbe()
	} else if dynamic {
		wrongGrant = remoteclient.DualProbe()
	}
	for _, transport := range []string{carrier.QUIC, carrier.TCP} {
		src := carrier.Source{IP: loop.Addr()}
		if _, err := remoteclient.Probe(ctx, src, s.Addr(), client, transport, wrongGrant); err == nil {
			t.Fatal("accepted mismatched probe", transport)
		}
		if _, err := remoteclient.Probe(ctx, src, s.Addr(), client, transport, probeTarget); err != nil || calls.Load() != 0 {
			t.Fatal("valid probe", transport, err)
		}
	}
	auth := remoteclient.NewCredentials()
	if dynamic {
		got, err := remoteclient.Probe(ctx, carrier.Source{IP: loop.Addr()}, s.Addr(), client, remoteclient.Split, probeTarget)
		if err != nil || got.Transport != carrier.TCP || !got.QUICReady || calls.Load() != 0 {
			t.Fatal("independent TCP + datagram probes", got, err)
		}
	}
	gateway := remoteclient.Exit{
		Node: s.Addr(), Identity: client, Public: dynamic, DualStack: dual,
		Sources:    []carrier.Source{{IP: loop.Addr()}, {IP: loop.Addr()}},
		Transports: []string{carrier.TCP, carrier.QUIC},
	}
	if dynamic {
		gateway.Transports[0] = remoteclient.Split
	}
	connect := func(dst netip.AddrPort) (*net.TCPConn, error) {
		exit := gateway
		if !dynamic || dst == rejected {
			// Exercise server authorization independently of client filtering.
			exit.Public, exit.DualStack, exit.Service = false, false, dst
		}
		clients.Go(func() {
			if c, err := proxy.AcceptTCP(); err == nil {
				_, _ = exit.ServeSOCKS(ctx, c, auth)
			}
		})
		return remoteclient.DialSOCKS(ctx, proxy.Addr().(*net.TCPAddr).AddrPort(), dst, auth)
	}
	// A paired client can still request a forbidden destination.
	if c, err := connect(rejected); c != nil || !errors.Is(err, remoteclient.ErrRefused) || calls.Load() != 0 {
		t.Fatal("unapproved origin reached TCP", err)
	}
	type pair struct{ app, origin *net.TCPConn }
	var open []pair
	for _, dst := range destinations {
		c, err := connect(dst)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(deadline)
		peer, err := origins[dst.String()].AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		defer peer.Close()
		peer.SetDeadline(deadline)
		open = append(open, pair{c, peer})
	}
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
	for _, p := range open {
		transfer(p.app, p.origin, up)
		transfer(p.origin, p.app, down)
		select {
		case r := <-results:
			if r.err != nil || r.stats.Received != uint64(len(up)) || r.stats.Sent != uint64(len(down)) ||
				len(r.stats.Paths) != 2 || r.stats.Adaptive == nil {
				t.Fatalf("wrong forwarding totals: %+v, %v", r.stats, r.err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if c, err := connect(service); c != nil || !errors.Is(err, remoteclient.ErrRefused) || !budget.Exhausted() || int(calls.Load()) != len(destinations) {
		t.Fatal("exhausted node accepted another origin dial", err)
	}
}
