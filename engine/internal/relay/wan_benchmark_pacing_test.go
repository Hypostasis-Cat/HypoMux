//go:build wanbenchmark

package relay

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

const wanDownMbps = 30

func wanCapValid(mode string, singleTransport bool, cap int) bool {
	return cap == 0 || cap == wanDownMbps && mode == "server" && singleTransport
}

// Hide GSO and batched I/O so each WriteTo sees the complete encrypted
// datagram. Reads (client uploads) go straight to the underlying socket.
type wanDownSocket struct {
	net.PacketConn
	lanes map[netip.Addr]*wanDownLane
}

type wanDownLane struct {
	mu   sync.Mutex
	next time.Time
}

func (s *wanDownSocket) SetReadBuffer(n int) error {
	return s.PacketConn.(*net.UDPConn).SetReadBuffer(n)
}

func (s *wanDownSocket) SetWriteBuffer(n int) error {
	return s.PacketConn.(*net.UDPConn).SetWriteBuffer(n)
}

func (s *wanDownSocket) WriteTo(p []byte, addr net.Addr) (int, error) {
	dst, ok := addr.(*net.UDPAddr)
	if !ok || dst == nil {
		return 0, errors.New("invalid UDP destination")
	}
	lane := s.lanes[dst.AddrPort().Addr().Unmap()]
	if lane == nil {
		return 0, errors.New("unapproved UDP destination")
	}
	// quic-go already queues up to eight sends per connection. Pace its
	// writer in place to preserve backpressure, send errors and packet order.
	// A reconnect or port change uses the same clock as its predecessor.
	lane.mu.Lock()
	defer lane.mu.Unlock()
	lane.pace(len(p))
	return s.PacketConn.WriteTo(p, addr)
}

// The caller owns the lane lock across pacing and socket write.
func (lane *wanDownLane) pace(n int) {
	now := time.Now()
	// Allow at most 2 ms of timer catch-up. Never bank idle seconds.
	if floor := now.Add(-2 * time.Millisecond); lane.next.Before(floor) {
		lane.next = floor
	}
	lane.next = lane.next.Add((time.Duration(n)*8*time.Microsecond + wanDownMbps - 1) / wanDownMbps)
	time.Sleep(time.Until(lane.next))
}

func wanPacedServer(cfg Config, allow []netip.Addr, downCap int) (*Server, error) {
	if !wanCapValid("server", cfg.Transport == carrier.QUIC || cfg.Transport == carrier.TCP, downCap) || downCap == 0 ||
		!policy.PublicNode(cfg.PublicIP) || !cfg.Dynamic || !cfg.DualStack || cfg.Options.Validate() != nil ||
		cfg.Options.Budget == nil || cfg.Options.Budget.Exhausted() || len(allow) == 0 || len(allow) > 4 {
		return nil, errors.New("invalid downlink benchmark")
	}
	lanes := make(map[netip.Addr]*wanDownLane, len(allow))
	for _, a := range allow {
		if !a.Is4() || lanes[a] != nil {
			return nil, errors.New("distinct IPv4 sources required")
		}
		lanes[a] = &wanDownLane{}
	}
	s := &Server{cfg: cfg, sessions: make(map[wire.Ticket]*session), seen: make(map[uint64]time.Time)}
	var err error
	if cfg.Transport == carrier.TCP {
		s.tcp, err = wanListenPacedTCP(cfg.Listen, cfg.Identity, lanes)
	} else {
		s.listener, err = carrier.ListenWANBenchmark(cfg.Listen, cfg.Identity, func(pc net.PacketConn) net.PacketConn {
			return &wanDownSocket{PacketConn: pc, lanes: lanes}
		})
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

type wanDownSink struct{ net.PacketConn }

func (wanDownSink) WriteTo(p []byte, _ net.Addr) (int, error) { return len(p), nil }

func TestWANDownCapClocks(t *testing.T) {
	if wanCapValid("client", true, 30) || wanCapValid("init-node", true, 30) ||
		wanCapValid("server", false, 30) || wanCapValid("server", true, 31) ||
		!wanCapValid("server", true, 30) || !wanCapValid("client", false, 0) {
		t.Fatal("cap flag validation")
	}
	synctest.Test(t, func(t *testing.T) {
		a, b := udpLoop.Addr(), netip.MustParseAddr("127.0.0.2")
		s := &wanDownSocket{PacketConn: wanDownSink{}, lanes: map[netip.Addr]*wanDownLane{a: {}, b: {}}}
		p := make([]byte, 1500)
		if _, err := s.WriteTo(p, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 3), Port: 43000}); err == nil {
			t.Fatal("accepted unknown IP")
		}
		for range 2 {
			time.Sleep(10 * time.Second)
			start := time.Now()
			var wg sync.WaitGroup
			for _, ip := range []netip.Addr{a, b} {
				wg.Go(func() {
					// 3,750,000 bytes per source, alternating ports.
					for i := range 2500 {
						dst := net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, uint16(43000+i%2)))
						if n, err := s.WriteTo(p, dst); n != len(p) || err != nil {
							t.Error(n, err)
							return
						}
					}
				})
			}
			wg.Wait()
			if elapsed := time.Since(start); elapsed != time.Second-2*time.Millisecond {
				t.Fatalf("independent 30 Mbps clocks took %s", elapsed)
			}
		}
	})
}

func TestWANDownCapLoopback(t *testing.T) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	allow := []netip.Addr{udpLoop.Addr(), netip.MustParseAddr("127.0.0.2")}
	s, err := listenWANProfileCap(udpLoop, udpNode, node, allow, flow.NewBudget(48<<20), carrier.QUIC, true, 30)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for _, sample := range []struct{ group, proto, direction string }{
		{"wired", "tcp", "down"}, {"both", "tcp", "down"}, {"both", "udp", "down"}, {"wired", "tcp", "up"},
	} {
		x := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true, Options: flow.Options{Selection: flow.Adaptive, BondingMode: "speed"}}
		for _, a := range allow {
			x.Sources = append(x.Sources, carrier.Source{IP: a})
			x.Transports = append(x.Transports, carrier.QUIC)
			if sample.group == "wired" {
				break
			}
		}
		r := wanTransferProfile(ctx, x, 1, sample.group, sample.proto, 8, 64, sample.direction, true, "")
		t.Logf("%s %s %s %.2f Mbps %v", sample.group, sample.proto, sample.direction, r.Mbps, r.Paths)
		if r.Error != "" || r.Bytes == 0 || sample.proto == "tcp" && r.Bytes != r.Requested {
			t.Fatal(r.Error, r.Bytes)
		}
		if sample.direction == "down" && r.Mbps > float64(wanDownMbps*len(x.Sources))*1.02 {
			t.Fatal("downlink exceeded combined allowance")
		}
	}
}
