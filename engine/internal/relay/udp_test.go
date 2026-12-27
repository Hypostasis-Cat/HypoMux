package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Swap only the final UDP address. No packet leaves loopback, even if
// the tested gateway fails to enforce its public address policy.
type mappedUDP struct {
	*net.UDPConn
	targets map[netip.AddrPort]netip.AddrPort
	t       *testing.T
}

func (m mappedUDP) WriteTo(b []byte, addr net.Addr) (int, error) {
	dst, ok := m.targets[addr.(*net.UDPAddr).AddrPort()]
	if !ok {
		m.t.Errorf("unexpected destination %v", addr)
		return 0, errors.New("unexpected destination")
	}
	return m.WriteToUDPAddrPort(b, dst)
}

func (m mappedUDP) ReadFrom(b []byte) (int, net.Addr, error) {
	n, addr, err := m.ReadFromUDPAddrPort(b)
	for public, local := range m.targets {
		if local == addr {
			return n, net.UDPAddrFromAddrPort(public), err
		}
	}
	return n, net.UDPAddrFromAddrPort(addr), err
}

type udpFixture struct {
	proxy   *net.TCPListener
	auth    remoteclient.Credentials
	budget  *flow.Budget
	exits   atomic.Int32
	exits6  atomic.Int32
	node    *Server
	live    *flow.Monitor
	results chan flow.Stats
}

var udpOne = netip.MustParseAddrPort("1.1.1.1:443")
var udpTwo = netip.MustParseAddrPort("8.8.8.8:8080")
var udpSix = netip.MustParseAddrPort("[2606:4700:4700::1111]:443")
var udpNode = netip.MustParseAddr("9.9.9.9")
var udpLoop = netip.MustParseAddrPort("127.0.0.1:0")

func newUDPFixture(t *testing.T, transports []string, budget *flow.Budget) *udpFixture {
	t.Helper()
	return udpFixtureWithOptions(t, transports, flow.Options{Budget: budget})
}

func udpFixtureWithOptions(t *testing.T, transports []string, options flow.Options) *udpFixture {
	t.Helper()
	return udpFixtureFor(t, transports, options, false, nil)
}

func udpFixtureFor(t *testing.T, transports []string, options flow.Options, dual bool, wrap carrier.WrapSocket, standby ...carrier.WrapSocket) *udpFixture {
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
	targets := make(map[netip.AddrPort]netip.AddrPort)
	addresses := []netip.AddrPort{udpOne, udpTwo}
	loop6 := netip.MustParseAddrPort("[::1]:0")
	if dual {
		addresses = append(addresses, udpSix)
	}
	for _, dst := range addresses {
		network, bind := "udp4", udpLoop
		if dst.Addr().Is6() {
			network, bind = "udp6", loop6
		}
		origin, err := net.ListenUDP(network, net.UDPAddrFromAddrPort(bind))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { origin.Close() })
		targets[dst] = origin.LocalAddr().(*net.UDPAddr).AddrPort()
		go func() {
			buf := make([]byte, 65535)
			for {
				n, addr, err := origin.ReadFromUDPAddrPort(buf)
				if err != nil {
					return
				}
				_, _ = origin.WriteToUDPAddrPort(buf[:n], addr)
			}
		}()
	}
	proxy, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(udpLoop))
	if err != nil {
		t.Fatal(err)
	}
	f := &udpFixture{proxy: proxy, auth: remoteclient.NewCredentials(), budget: options.Budget,
		live: new(flow.Monitor), results: make(chan flow.Stats, 1)}
	s, err := Listen(Config{Listen: udpLoop, Identity: server, Dynamic: true, DualStack: dual, PublicIP: udpNode,
		Options: options, MaxSessions: 1, Result: func(stats flow.Stats, _ error) { f.results <- stats }})
	if err != nil {
		t.Fatal(err)
	}
	f.node = s
	s.listenUDP6 = func() (net.PacketConn, error) {
		f.exits6.Add(1)
		local, err := net.ListenUDP("udp6", net.UDPAddrFromAddrPort(loop6))
		return mappedUDP{local, targets, t}, err
	}
	s.listenUDP = func() (net.PacketConn, error) {
		f.exits.Add(1)
		local, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(udpLoop))
		return mappedUDP{local, targets, t}, err
	}
	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	exit := remoteclient.Exit{Node: s.Addr(), Public: true, DualStack: dual, Identity: client, Transports: transports,
		Options: flow.Options{Live: f.live, BondingMode: options.BondingMode}}
	exit.Wrap[0] = wrap
	copy(exit.Wrap[1:], standby)
	for i, mode := range transports {
		exit.Sources = append(exit.Sources, carrier.Source{IP: udpLoop.Addr()})
		if mode == "tcp" {
			exit.Wrap[i] = func(pc net.PacketConn) net.PacketConn {
				t.Error("TCP-only interface used for UDP")
				return pc
			}
		}
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		c, err := proxy.AcceptTCP()
		if err == nil {
			_, _ = exit.ServeSOCKS(ctx, c, f.auth)
		}
	}()
	t.Cleanup(func() {
		cancel()
		_ = proxy.Close()
		<-stopped
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return f
}

func associate(t *testing.T, address string, auth remoteclient.Credentials, hint netip.AddrPort) (net.Conn, *net.UDPConn) {
	t.Helper()
	c, err := net.DialTimeout("tcp4", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(5 * time.Second))
	roundTrip := func(req []byte, n int) []byte {
		t.Helper()
		if _, err := c.Write(req); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(c, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	if !bytes.Equal(roundTrip([]byte{5, 1, 2}, 2), []byte{5, 2}) {
		t.Fatal("auth method")
	}
	u := append([]byte{1, byte(len(auth.User))}, auth.User...)
	u = append(u, byte(len(auth.Password)))
	if !bytes.Equal(roundTrip(append(u, auth.Password...), 2), []byte{1, 0}) {
		t.Fatal("auth")
	}
	req := []byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}
	if hint.Addr().Is6() {
		req = append([]byte{5, 3, 0, 4}, make([]byte, 18)...)
	}
	copy(req[4:], wire.Target(hint))
	res := roundTrip(req, 10)
	if res[1] != 0 {
		return c, nil
	}
	if !bytes.Equal(res[:4], []byte{5, 0, 0, 1}) {
		t.Fatal("invalid bind address")
	}
	bound := netip.AddrPortFrom(netip.AddrFrom4([4]byte(res[4:8])), binary.BigEndian.Uint16(res[8:]))
	if !bound.Addr().IsLoopback() || bound.Port() == 0 {
		t.Fatal("unsafe bind", bound)
	}
	sock, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(bound))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sock.Close() })
	sock.SetDeadline(time.Now().Add(4 * time.Second))
	return c, sock
}

func udpRequest(dst netip.AddrPort, data []byte) []byte {
	kind := byte(1)
	if dst.Addr().Is6() {
		kind = 4
	}
	return append(append([]byte{0, 0, 0, kind}, wire.Target(dst)...), data...)
}

func udpExchange(t *testing.T, sock *net.UDPConn, dst netip.AddrPort, data []byte) {
	t.Helper()
	request := udpRequest(dst, data)
	if _, err := sock.Write(request); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 65535)
	n, err := sock.Read(buf)
	if err != nil || !bytes.Equal(buf[:n], request) {
		t.Fatalf("UDP echo, got %d want %d, err %v", n, len(request), err)
	}
}

func TestGatewayDatagrams(t *testing.T) {
	f := newUDPFixture(t, []string{"tcp", "auto", "split"}, flow.NewMeter())
	c, sock := associate(t, f.proxy.Addr().String(), f.auth, netip.AddrPort{})
	if sock == nil {
		t.Fatal("UDP rejected")
	}
	for _, addr := range []string{"127.0.0.1:8080", "9.9.9.9:443", "1.1.1.1:22"} {
		_, _ = sock.Write(udpRequest(netip.MustParseAddrPort(addr), []byte("bad")))
	}
	udpExchange(t, sock, udpOne, bytes.Repeat([]byte{0, 1}, 720))
	other, err := net.DialUDP("udp4", nil, sock.RemoteAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_, _ = other.Write(udpRequest(udpOne, []byte("wrong source")))
	udpExchange(t, sock, udpTwo, []byte{42})
	udpExchange(t, sock, udpOne, nil)
	if f.budget.Used() != 2*1441 || f.exits.Load() != 1 {
		t.Fatal("unexpected accounting", f.budget.Used(), f.exits.Load())
	}
	c.Close()
}

func TestGatewayDatagramLimits(t *testing.T) {
	t.Run("idle", func(t *testing.T) {
		f := udpFixtureWithOptions(t, []string{"quic"}, flow.Options{IdleTimeout: 300 * time.Millisecond})
		c, sock := associate(t, f.proxy.Addr().String(), f.auth, udpOne)
		if sock == nil {
			t.Fatal("UDP rejected")
		}
		if _, err := c.Read(make([]byte, 1)); err != io.EOF {
			t.Fatal("idle association did not release the control connection", err)
		}
	})
	t.Run("tcp-only", func(t *testing.T) {
		f := newUDPFixture(t, []string{"tcp"}, flow.NewMeter())
		if _, sock := associate(t, f.proxy.Addr().String(), f.auth, udpOne); sock != nil || f.exits.Load() != 0 {
			t.Fatal("unexpected UDP fallback")
		}
	})
	t.Run("quota", func(t *testing.T) {
		f := newUDPFixture(t, []string{"split"}, flow.NewBudget(3))
		c, sock := associate(t, f.proxy.Addr().String(), f.auth, udpOne)
		if sock == nil {
			t.Fatal("UDP rejected")
		}
		udpExchange(t, sock, udpOne, []byte{42})
		_, _ = sock.Write(udpRequest(udpTwo, []byte("exceeds shared quota")))
		if _, err := c.Read(make([]byte, 1)); err != io.EOF || f.budget.Used() != 2 {
			t.Fatal("quota failed to stop UDP", err, f.budget.Used())
		}
	})
}

func TestBoundedDatagramPeers(t *testing.T) {
	a := &udpAssociation{node: udpNode, peers: make(map[netip.AddrPort]udpPeer)}
	for _, addr := range []string{"127.0.0.1:8080", "169.254.169.254:80", "9.9.9.9:443", "1.1.1.1:22"} {
		if _, ok := a.allow(netip.MustParseAddrPort(addr)); ok {
			t.Fatal("accepted", addr)
		}
	}
	for i := range maxUDPPeers {
		addr := netip.AddrPortFrom(udpOne.Addr(), uint16(1024+i))
		a.peers[addr] = udpPeer{lastSeen: time.Now(), checked: time.Now()}
	}
	if _, ok := a.allow(udpTwo); ok {
		t.Fatal("peer limit ignored")
	}
	a.peers[netip.AddrPortFrom(udpOne.Addr(), 1024)] = udpPeer{lastSeen: time.Now().Add(-2 * time.Minute)}
	if _, ok := a.allow(udpTwo); !ok || len(a.peers) != maxUDPPeers-1 {
		t.Fatal("stale peer did not expire")
	}
}

func TestUDPDownlinkRenewsOnlyActivePeer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &udpAssociation{peers: map[netip.AddrPort]udpPeer{
			udpOne: {lastSeen: time.Now()},
			udpTwo: {lastSeen: time.Now()},
		}}
		for range 20 {
			time.Sleep(udpPeerIdle / 2)
			if !a.acceptReply(udpOne) {
				t.Fatal("active downlink was cut off")
			}
		}
		if a.acceptReply(udpTwo) || a.acceptReply(netip.AddrPortFrom(udpOne.Addr(), 8443)) {
			t.Fatal("inactive or unsolicited tuple accepted")
		}
		time.Sleep(udpPeerIdle)
		if a.acceptReply(udpOne) {
			t.Fatal("stale peer resumed without a new request")
		}
	})
}
