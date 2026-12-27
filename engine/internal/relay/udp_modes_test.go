package relay

import (
	"bytes"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Drop incoming and outgoing packets while keeping QUIC alive. This
// exercises delivery during a transient outage before detection or JOIN.
type mirrorSocket struct {
	net.PacketConn
	blocked *atomic.Bool
}

func (s mirrorSocket) WriteTo(b []byte, addr net.Addr) (int, error) {
	if s.blocked.Load() {
		return len(b), nil
	}
	return s.PacketConn.WriteTo(b, addr)
}

func (s mirrorSocket) ReadFrom(b []byte) (int, net.Addr, error) {
	for {
		n, addr, err := s.PacketConn.ReadFrom(b)
		if !s.blocked.Load() || err != nil {
			return n, addr, err
		}
	}
}

func TestUDPModesBothDirectionsAndAccounting(t *testing.T) {
	for _, mode := range []string{wire.ModeAuto, wire.ModeSpeed, wire.ModeLatency, wire.ModeRedundant, wire.ModeFailover} {
		t.Run(mode, func(t *testing.T) {
			var off [2]atomic.Bool
			wrap := func(i int) carrier.WrapSocket {
				return func(pc net.PacketConn) net.PacketConn { return mirrorSocket{pc, &off[i]} }
			}
			meter := flow.NewMeter()
			f := udpFixtureFor(t, []string{"quic", "quic"}, flow.Options{Budget: meter, BondingMode: mode}, true, wrap(0), wrap(1))
			c, sock := associate(t, f.proxy.Addr().String(), f.auth, netip.AddrPort{})
			if sock == nil {
				t.Fatal("UDP mode rejected")
			}
			waitUDPPath(t, f, 0, "active")
			waitUDPPath(t, f, 1, "active")
			var total uint64
			for i := range 8 {
				// Repeated payloads are independent messages, even when
				// fragmented and mirrored on two separate connections.
				dst := udpOne
				if i%2 == 0 {
					dst = udpSix
				}
				payload := bytes.Repeat([]byte("packet"), 240)
				if mode == wire.ModeRedundant && (i == 4 || i == 5) {
					off[i%2].Store(true)
				}
				udpExchange(t, sock, dst, payload)
				off[i%2].Store(false)
				total += uint64(len(payload))
			}
			_ = sock.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			if n, err := sock.Read(make([]byte, 2048)); err == nil {
				t.Fatal("application saw duplicate", n)
			}
			c.Close()
			select {
			case stats := <-f.results:
				if stats.Sent != total || stats.Received != total || meter.Used() != 2*total ||
					f.exits.Load() != 1 || f.exits6.Load() != 1 {
					t.Fatalf("UDP accounting %+v used=%d", stats, meter.Used())
				}
				if mode == wire.ModeFailover && (stats.Paths[1].Delivered != 0 || stats.Paths[1].Received != 0) {
					t.Fatal("standby leaked traffic", stats)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("association leaked")
			}
		})
	}
}

func TestUDPFailoverWithLiveStandbyAndFailback(t *testing.T) {
	var off atomic.Bool
	f := udpFixtureFor(t, []string{"quic", "quic"}, flow.Options{Budget: flow.NewMeter(), BondingMode: wire.ModeFailover}, true,
		func(pc net.PacketConn) net.PacketConn { return mirrorSocket{pc, &off} })
	c, sock := associate(t, f.proxy.Addr().String(), f.auth, netip.AddrPort{})
	if sock == nil {
		t.Fatal("UDP failover rejected")
	}
	waitUDPPath(t, f, 0, "active")
	waitUDPPath(t, f, 1, "active")
	udpExchange(t, sock, udpOne, []byte("a"))
	off.Store(true)
	waitUDPPath(t, f, 0, "offline")
	sock.SetDeadline(time.Now().Add(3 * time.Second))
	udpExchange(t, sock, udpOne, []byte("bb"))
	off.Store(false)
	waitUDPPath(t, f, 0, "active")
	sock.SetDeadline(time.Now().Add(3 * time.Second))
	udpExchange(t, sock, udpOne, []byte("cccc"))
	c.Close()
	select {
	case stats := <-f.results:
		p, q := stats.Paths[0], stats.Paths[1]
		if p.Generation < 2 || p.Delivered != 5 || p.Received != 5 || q.Delivered != 2 || q.Received != 2 || f.exits.Load() != 1 {
			t.Fatal("UDP failover or failback", stats)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing UDP completion")
	}
}
