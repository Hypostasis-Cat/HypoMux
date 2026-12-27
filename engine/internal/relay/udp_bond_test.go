package relay

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

func waitUDPPath(t *testing.T, f *udpFixture, index int, want string) {
	t.Helper()
	limit := time.Now().Add(5 * time.Second)
	for {
		p := f.live.Sample(index, 100+index, time.Now())
		if p.State == want && (want != "active" || p.UDP == 1) {
			return
		}
		if time.Now().After(limit) {
			t.Fatalf("path %d: got %+v want %s", index, p, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUDPBondDualStackAndCounters(t *testing.T) {
	meter := flow.NewMeter()
	f := udpFixtureFor(t, []string{"split", "tcp", "auto"}, flow.Options{Budget: meter}, true, nil)
	c, sock := associate(t, f.proxy.Addr().String(), f.auth, udpSix)
	if sock == nil {
		t.Fatal("dual-stack UDP rejected")
	}
	waitUDPPath(t, f, 0, "active")
	waitUDPPath(t, f, 2, "active")
	start := time.Now()
	for i := range 3 {
		f.live.Sample(i, i+100, start)
	}
	// Never authorize a private, mapped or reserved address. An unexpected
	// destination would also fail the socket mapper in this test.
	for _, literal := range []string{"[::1]:443", "[fc00::1]:443", "[2001:db8::1]:443", "[2606:4700:4700::1111]:53"} {
		_, _ = sock.Write(udpRequest(netip.MustParseAddrPort(literal), []byte("forbidden")))
	}
	mapped := netip.MustParseAddr("::ffff:1.1.1.1").As16()
	_, _ = sock.Write(append(append([]byte{0, 0, 0, 4}, mapped[:]...), 1, 187, 42))
	for i := range 8 {
		// The same tuple must cross both interfaces in both directions.
		udpExchange(t, sock, udpSix, bytes.Repeat([]byte{byte(i)}, 1400))
	}
	for i := range 4 {
		udpExchange(t, sock, udpOne, bytes.Repeat([]byte{byte(i)}, 200))
	}
	if meter.Used() != 24000 || f.exits.Load() != 1 || f.exits6.Load() != 1 {
		t.Fatalf("usage=%d exits=%d+%d", meter.Used(), f.exits.Load(), f.exits6.Load())
	}
	var first [3]flow.PathSample
	for i := range first {
		first[i] = f.live.Sample(i, i+100, start.Add(time.Second))
		p := first[i]
		if i == 1 {
			if p.State != "idle" || p.UDP != 0 || p.UpBPS+p.DownBPS != 0 {
				t.Fatal("used TCP-only path", p)
			}
		} else if p.State != "active" || p.UDP != 1 || p.UpBPS == 0 || p.DownBPS == 0 {
			t.Fatal("missing live UDP contribution", p)
		}
	}
	c.Close()
	select {
	case stats := <-f.results:
		if stats.Sent != 12000 || stats.Received != 12000 || len(stats.Paths) != 3 {
			t.Fatal(stats)
		}
		for _, i := range []int{0, 2} {
			// The final WriteTo and Track.Add can straddle our first sample.
			last := f.live.Sample(i, i+100, start.Add(2*time.Second))
			if stats.Paths[i].Delivered != 6000 || stats.Paths[i].Received != 6000 ||
				first[i].UpBPS+last.UpBPS != 48000 || first[i].DownBPS+last.DownBPS != 48000 {
				t.Fatal("incorrect per-path accounting", stats.Paths)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("closing SOCKS did not release the shared UDP session")
	}
}

type udpBlackhole struct {
	net.PacketConn
	blocked *atomic.Bool
}

func (s *udpBlackhole) WriteTo(data []byte, addr net.Addr) (int, error) {
	if s.blocked.Load() {
		return len(data), nil
	}
	return s.PacketConn.WriteTo(data, addr)
}

func TestUDPBondBlackholeAndRejoin(t *testing.T) {
	var blocked atomic.Bool
	f := udpFixtureFor(t, []string{"split", "quic"}, flow.Options{Budget: flow.NewMeter()}, true, func(pc net.PacketConn) net.PacketConn {
		return &udpBlackhole{pc, &blocked}
	})
	c, sock := associate(t, f.proxy.Addr().String(), f.auth, netip.AddrPort{})
	if sock == nil {
		t.Fatal("UDP rejected")
	}
	waitUDPPath(t, f, 0, "active")
	waitUDPPath(t, f, 1, "active")
	udpExchange(t, sock, udpOne, []byte("initial"))
	blocked.Store(true)
	waitUDPPath(t, f, 0, "offline")
	// The downlink has its own health deadline. Repeat only new application
	// messages while the server finishes detecting the one-way outage.
	survived := false
	for i := range 16 {
		sock.SetDeadline(time.Now().Add(150 * time.Millisecond))
		packet := udpRequest(udpOne, []byte{byte(i)})
		if _, err := sock.Write(packet); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 100)
		if n, err := sock.Read(buf); err == nil && bytes.Equal(buf[:n], packet) {
			survived = true
			break
		}
	}
	if !survived {
		t.Fatal("healthy path failed during black hole")
	}
	blocked.Store(false)
	waitUDPPath(t, f, 0, "active")
	sock.SetDeadline(time.Now().Add(3 * time.Second))
	for range 4 {
		udpExchange(t, sock, udpOne, []byte("resumed"))
	}
	if f.exits.Load() != 1 {
		t.Fatal("changed origin socket", f.exits.Load())
	}
	c.Close()
	select {
	case stats := <-f.results:
		if len(stats.Paths) != 2 || stats.Paths[0].Generation < 2 || stats.Paths[0].Received == 0 || stats.Paths[1].Received == 0 {
			t.Fatal("did not rejoin existing association", stats)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("UDP mapping survived close")
	}
}

func TestUDPBondSinglePathReconnect(t *testing.T) {
	opened := make(chan net.PacketConn, 2)
	f := udpFixtureFor(t, []string{"split"}, flow.Options{Budget: flow.NewMeter()}, true, func(pc net.PacketConn) net.PacketConn {
		select {
		case opened <- pc:
		default:
		}
		return pc
	})
	c, sock := associate(t, f.proxy.Addr().String(), f.auth, netip.AddrPort{})
	if sock == nil {
		t.Fatal("single UDP path rejected")
	}
	udpExchange(t, sock, udpSix, []byte("before"))
	// Close the sole underlying UDP socket, leaving the original SOCKS
	// association open. No path remains until the same slot rejoins.
	_ = (<-opened).Close()
	select {
	case <-opened:
	case <-time.After(4 * time.Second):
		t.Fatal("missing UDP redial")
	}
	waitUDPPath(t, f, 0, "active")
	sock.SetDeadline(time.Now().Add(3 * time.Second))
	udpExchange(t, sock, udpSix, []byte("after"))
	c.Close()
	select {
	case stats := <-f.results:
		if f.exits6.Load() != 1 || len(stats.Paths) != 1 || stats.Paths[0].Generation < 2 || stats.Received != 11 || stats.Sent != 11 {
			t.Fatal("missing in-session recovery", stats)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("UDP mapping survived close")
	}
}

func TestUDPBondIdleQuotaAndNoFallback(t *testing.T) {
	for _, tc := range []struct {
		name, transport string
		options         flow.Options
	}{
		{"tcp-only", "tcp", flow.Options{}},
		{"idle", "split", flow.Options{IdleTimeout: 300 * time.Millisecond}},
		{"quota", "split", flow.Options{Budget: flow.NewBudget(3)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := udpFixtureFor(t, []string{tc.transport}, tc.options, true, nil)
			c, sock := associate(t, f.proxy.Addr().String(), f.auth, netip.AddrPort{})
			if tc.transport == "tcp" {
				if sock != nil || f.exits.Load()+f.exits6.Load() != 0 {
					t.Fatal("unauthorized fallback")
				}
				return
			}
			if sock == nil {
				t.Fatal("single path failed")
			}
			if tc.name == "quota" {
				udpExchange(t, sock, udpSix, []byte{42})
				_, _ = sock.Write(udpRequest(udpOne, []byte("excess")))
			}
			if _, err := c.Read(make([]byte, 1)); err != io.EOF {
				t.Fatal("idle or quota limit did not close the client", err)
			}
			if tc.name == "quota" && f.budget.Used() != 2 {
				t.Fatal("overspend", f.budget.Used())
			}
		})
	}
}

func TestUDPBondTicketScope(t *testing.T) {
	var device [32]byte
	ticket := wire.Ticket{1, 2, 3}
	b := &udpBond{ctx: t.Context(), id: 9, count: 2, device: device, ticket: ticket}
	b.generation[0] = 1
	s := &Server{bonds: map[wire.Ticket]*udpBond{ticket: b}}
	join := func(ctx context.Context, d [32]byte, key wire.Ticket, id uint64, slot byte, gen uint32) bool {
		got, reply := s.registerUDP(ctx, new(carrier.Path), d, wire.Frame{Kind: wire.UDPJoin, Flow: id, Body: key.JoinBody(slot, gen)})
		if got == nil {
			return false
		}
		got.workers.Done()
		return got == b && reply.Kind == wire.JoinOK
	}
	if join(t.Context(), [32]byte{1}, ticket, 9, 0, 2) || join(t.Context(), device, wire.Ticket{}, 9, 0, 2) ||
		join(t.Context(), device, ticket, 10, 0, 2) || join(t.Context(), device, ticket, 9, 2, 1) ||
		join(t.Context(), device, ticket, 9, 0, 1) || join(t.Context(), device, ticket, 9, 0, 4097) ||
		!join(t.Context(), device, ticket, 9, 0, 2) || join(t.Context(), device, ticket, 9, 0, 2) {
		t.Fatal("UDP JOIN scope")
	}
	// The previous generation may have been waiting behind a rate limit.
	// The stale slot must be rejected before touching any network socket.
	s.writeUDP(b, &carrier.Path{Index: 0, Generation: 1}, udpSix, []byte("stale"))
}
