package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

func TestAutoListenerRetriesOnlyEphemeralBindConflicts(t *testing.T) {
	_, identity := gatewayTestIdentities(t)
	cfg := Config{Listen: udpLoop, Identity: identity, Transport: carrier.Auto}
	var rejected netip.AddrPort
	udp, tcp, err := listenAuto(cfg, func(addr netip.AddrPort, id *tls.Config) (net.Listener, error) {
		if !rejected.IsValid() {
			rejected = addr
			return nil, &net.OpError{Op: "listen", Net: "tcp4", Err: os.NewSyscallError("bind", os.ErrPermission)}
		}
		return carrier.ListenTCP(addr, id)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	bound := udp.Addr().(*net.UDPAddr).AddrPort()
	if err := udp.Close(); err != nil {
		t.Fatal(err)
	}
	if rejected.Port() == 0 || bound.Port() == 0 || bound != tcp.Addr().(*net.TCPAddr).AddrPort() {
		t.Fatal("expected a shared TCP and QUIC port after retry", rejected, bound, tcp.Addr())
	}
	// The rejected pair must not leave the first UDP socket behind.
	probe, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(rejected))
	if err != nil {
		t.Fatal("rejected UDP port still busy", err)
	}
	probe.Close()

	// Keep the TCP half occupied. A fixed gateway must fail on that port.
	cfg.Listen = bound
	if u, l, err := listenAuto(cfg, carrier.ListenTCP); err == nil {
		u.Close()
		l.Close()
		t.Fatal("fixed listener silently changed ports")
	}

	cfg.Listen = udpLoop
	calls := 0
	failure := os.NewSyscallError("socket", os.ErrPermission)
	_, _, err = listenAuto(cfg, func(netip.AddrPort, *tls.Config) (net.Listener, error) {
		calls++
		return nil, failure
	})
	if calls != 1 || !errors.Is(err, failure) {
		t.Fatal("non-bind error was retried or masked", calls, err)
	}
}

func TestTicketScopeAndTombstone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &Server{cfg: Config{MaxSessions: 1, Lifetime: time.Minute}, sessions: map[wire.Ticket]*session{}, seen: map[uint64]time.Time{}}
	device := [32]byte{23}
	for _, body := range [][]byte{nil, {2}, {2, 0}, {2, 2}, {wire.MaxPaths + 1, 2}} {
		if _, _, err := s.register(ctx, device, wire.Frame{Kind: wire.HelloAt, Flow: 7, Body: body}, &carrier.Path{}); err == nil {
			t.Fatal("accepted an invalid initial slot", body)
		}
	}
	hello := wire.Frame{Kind: wire.Hello, Flow: 7, Body: []byte{2}}
	e, welcome, err := s.register(ctx, device, hello, &carrier.Path{})
	if err != nil || welcome.Kind != wire.Welcome || e.ticket == (wire.Ticket{}) {
		t.Fatal("hello", err)
	}
	if _, _, err = s.register(ctx, device, hello, &carrier.Path{}); err == nil {
		t.Fatal("session quota")
	}
	join := func(key wire.Ticket, who [32]byte, flow uint64, i byte, g uint32) error {
		_, _, err := s.register(ctx, who, wire.Frame{Kind: wire.Join, Flow: flow, Body: key.JoinBody(i, g)}, &carrier.Path{})
		return err
	}
	if join(wire.Ticket{}, device, 7, 1, 1) == nil || join(e.ticket, [32]byte{}, 7, 1, 1) == nil ||
		join(e.ticket, device, 6, 1, 1) == nil || join(e.ticket, device, 7, 2, 1) == nil ||
		join(e.ticket, device, 7, 1, 0) == nil || join(e.ticket, device, 7, 0, 1) == nil {
		t.Fatal("invalid JOIN accepted")
	}
	if join(e.ticket, device, 7, 1, 1) != nil || join(e.ticket, device, 7, 1, 2) != nil {
		t.Fatal("valid JOIN rejected")
	}
	if join(e.ticket, device, 7, 1, 1) == nil || join(e.ticket, device, 7, 1, 2) == nil {
		t.Fatal("old generation accepted")
	}
	e.stop()
	s.group.Wait()
	if len(s.sessions) != 0 || join(e.ticket, device, 7, 1, 3) == nil {
		t.Fatal("stale ticket resurrected session")
	}
	if _, _, err = s.register(ctx, device, hello, &carrier.Path{}); err == nil {
		t.Fatal("replayed flow accepted after cleanup")
	}
}

func TestRejectProbeBeyondAllowance(t *testing.T) {
	service := netip.MustParseAddrPort("192.0.2.1:7443")
	s := &Server{cfg: Config{Service: service}, samples: (1 << 20) / wire.ProbeSize, since: time.Now()}
	f := wire.Frame{Kind: wire.Probe, Flow: 1, Body: wire.Target(service)}
	if err := s.probe(nil, f); err != flow.ErrQuota {
		t.Fatal("diagnostic allowance", err)
	}
	if s.samples != (1<<20)/wire.ProbeSize || len(s.sessions) != 0 {
		t.Fatal("over-quota probe modified state")
	}
}

func TestPublicGrantBoundToSession(t *testing.T) {
	s := &Server{cfg: Config{Dynamic: true, PublicIP: netip.MustParseAddr("9.9.9.9"), Listen: netip.MustParseAddrPort("8.8.8.8:7443")}}
	e := &session{request: make(chan struct{})}
	for _, bad := range []string{"9.9.9.9:443", "8.8.8.8:443", "1.1.1.1:22", "127.0.0.1:443", "169.254.169.254:80", "192.168.1.1:8080"} {
		if s.bindTarget(e, wire.Target(netip.MustParseAddrPort(bad))) {
			t.Fatal("accepted", bad)
		}
	}
	if s.bindTarget(e, make([]byte, 6)) || s.bindTarget(e, nil) {
		t.Fatal("accepted invalid OPEN")
	}
	select {
	case <-e.request:
		t.Fatal("invalid OPEN triggered dial")
	default:
	}
	a, b := netip.MustParseAddrPort("1.1.1.1:443"), netip.MustParseAddrPort("1.1.1.1:8443")
	if !s.bindTarget(e, wire.Target(a)) || s.bindTarget(e, wire.Target(b)) || !s.bindTarget(e, wire.Target(a)) || e.target != a {
		t.Fatal("a later path changed its destination")
	}
	if err := s.probe(nil, wire.Frame{Kind: wire.Probe, Flow: 2, Body: wire.Target(a)}); err != wire.ErrProtocol {
		t.Fatal("fixed grant confused with public probe", err)
	}
}

func TestNoRemoteTargetSelection(t *testing.T) {
	for _, dst := range []string{"127.0.0.1:22", "169.254.169.254:8080", "[::1]:9999", "10.0.0.1:8080", "192.0.2.1:8080", "0.0.0.0:5000"} {
		cfg := Config{Service: netip.MustParseAddrPort("192.0.2.1:7443"), Target: netip.MustParseAddrPort(dst)}
		if _, err := Listen(cfg); err == nil || err.Error() != "expected a fixed, unprivileged IPv4 loopback target and service" {
			t.Fatal(dst, err)
		}
	}
}

// The fixed public mode must reject unsafe configurations before even
// attempting to bind a listener. These literals are never dialed.
func TestFixedOriginGuard(t *testing.T) {
	origin := netip.MustParseAddrPort("1.1.1.1:443")
	initial := Config{Listen: netip.MustParseAddrPort("127.0.0.1:0"), PublicIP: netip.MustParseAddr("9.9.9.9"), Target: origin, Service: origin, Options: flow.Options{Budget: flow.NewBudget(100)}}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.Options.Budget = nil },
		func(c *Config) { c.PublicIP = c.Target.Addr() },
		func(c *Config) { c.Listen = c.Target },
		func(c *Config) { c.Service = netip.MustParseAddrPort("1.1.1.2:443") },
		func(c *Config) { c.Target = netip.MustParseAddrPort("127.0.0.1:8080"); c.Service = c.Target },
	} {
		cfg := initial
		mutate(&cfg)
		if _, err := Listen(cfg); err != policy.ErrTarget {
			t.Fatal("unsafe origin reached listener setup", err)
		}
	}
}
