package relay

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

func TestTicketScopeAndTombstone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &Server{cfg: Config{MaxSessions: 1, Lifetime: time.Minute}, sessions: map[wire.Ticket]*session{}, seen: map[uint64]time.Time{}}
	device := [32]byte{23}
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
