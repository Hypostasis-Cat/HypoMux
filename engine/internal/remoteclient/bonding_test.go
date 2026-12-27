package remoteclient_test

import (
	"bytes"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func modeEcho(t *testing.T, c *net.TCPConn, payload []byte) {
	t.Helper()
	if _, err := c.Write(payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("echo corrupted or interrupted: %v", err)
	}
}

func finishEcho(t *testing.T, c *net.TCPConn) {
	t.Helper()
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if rest, err := io.ReadAll(c); err != nil || len(rest) != 0 {
		t.Fatal("duplicate user bytes or broken half-close", len(rest), err)
	}
}

func waitBondPaths(t *testing.T, m *flow.Monitor) {
	t.Helper()
	for i := range 2 {
		deadline := time.Now().Add(3 * time.Second)
		for m.Sample(i, i, time.Now()).TCP != 1 {
			if time.Now().After(deadline) {
				t.Fatal("path not ready", i)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestTCPBondingModesDuplex(t *testing.T) {
	for _, mode := range []string{"auto", "speed", "latency", "redundant", "failover"} {
		t.Run(mode, func(t *testing.T) {
			meter := flow.NewMeter()
			transport := carrier.QUIC
			if mode == wire.ModeLatency || mode == wire.ModeFailover {
				transport = carrier.TCP
			}
			f := newTransportFixture(t, 2, flow.Options{Selection: flow.Adaptive, Budget: meter}, service, transport)
			f.exit.Transports = []string{transport, transport}
			f.exit.Options = flow.Options{Selection: flow.Adaptive, BondingMode: mode, Live: new(flow.Monitor)}
			f.start(func(c *net.TCPConn) { _, _ = io.Copy(c, c); _ = c.CloseWrite() })
			c := f.dial(t)
			waitBondPaths(t, f.exit.Options.Live)
			data := bytes.Repeat([]byte("bond"), 2048)
			for range 10 {
				modeEcho(t, c, data)
			}
			finishEcho(t, c)
			n := 10 * len(data)
			stats := f.verify(t, n, n)
			if meter.Used() != uint64(2*n) {
				t.Fatal("logical quota charged per copy", meter.Used())
			}
			switch mode {
			case wire.ModeFailover:
				if stats.Paths[1].Assigned != 0 || stats.Paths[1].Received != 0 {
					t.Fatal("healthy primary used standby for application traffic", stats)
				}
			case wire.ModeRedundant:
				if stats.Duplicate == 0 || stats.Paths[0].Assigned+stats.Paths[1].Assigned <= uint64(n) {
					t.Fatal("missing uplink or downlink mirror", stats)
				}
			}
		})
	}
}

func TestTCPFailoverLiveBlackhole(t *testing.T) {
	var blocked atomic.Bool
	opts := flow.Options{PathTimeout: 3 * time.Second}
	f := newFixture(t, 2, opts)
	f.exit.Options.BondingMode = wire.ModeFailover
	f.exit.Options.Live = new(flow.Monitor)
	f.exit.Wrap[0] = func(pc net.PacketConn) net.PacketConn { return blackhole{pc, &blocked} }
	f.start(func(c *net.TCPConn) { _, _ = io.Copy(c, c); _ = c.CloseWrite() })
	c := f.dial(t)
	waitBondPaths(t, f.exit.Options.Live)
	first := bytes.Repeat([]byte{1}, 8192)
	modeEcho(t, c, first)
	blocked.Store(true)
	during := bytes.Repeat([]byte{2}, 128<<10)
	// Both directions should be carried on the standby before the hard
	// disconnect. The application never closes or reconnects the socket.
	_ = c.SetDeadline(time.Now().Add(2500 * time.Millisecond))
	modeEcho(t, c, during)
	blocked.Store(false)
	_ = c.SetDeadline(time.Now().Add(6 * time.Second))
	modeEcho(t, c, []byte("live"))
	finishEcho(t, c)
	total := len(first) + len(during) + 4
	stats := f.verify(t, total, total)
	if stats.Paths[1].Delivered < uint64(len(during)) || stats.Paths[1].Received < uint64(len(during)) ||
		stats.Paths[1].Repaired == 0 || stats.Paths[0].Generation != 1 {
		t.Fatal("standby takeover failed", stats)
	}
}

func TestFailoverCanStartWithUnavailablePinnedCarrier(t *testing.T) {
	for _, pinned := range [][]string{{carrier.QUIC, carrier.TCP}, {carrier.TCP, carrier.QUIC}} {
		t.Run(pinned[0]+"-offline", func(t *testing.T) {
			f := newTransportFixture(t, 2, flow.Options{}, splitService, pinned[1])
			f.exit.Public, f.exit.Service = true, netip.AddrPort{}
			f.exit.Transports = pinned
			f.exit.Options.BondingMode = wire.ModeFailover
			f.start(func(c *net.TCPConn) { _, _ = io.Copy(c, c); _ = c.CloseWrite() })
			c, err := splitDial(t, f)
			if err != nil {
				t.Fatal("healthy standby could not start", err)
			}
			modeEcho(t, c, []byte("one"))
			finishEcho(t, c)
			stats := f.verify(t, 3, 3)
			if stats.Paths[1].Delivered != 3 || stats.Paths[0].Assigned != 0 {
				t.Fatal("pinned protocol changed", stats)
			}
		})
	}
	if remoteclient.ValidBondingMode("unknown") {
		t.Fatal("unknown mode accepted")
	}
}
