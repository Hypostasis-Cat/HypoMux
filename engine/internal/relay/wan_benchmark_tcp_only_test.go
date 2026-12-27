//go:build wanbenchmark

package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Wrap the raw socket below TLS. The regular server still accepts *tls.Conn
// and checks the paired device, ALPN and TLS version in carrier.NewTCPPath.
func wanListenPacedTCP(bind netip.AddrPort, identity *tls.Config, lanes map[netip.Addr]*wanDownLane) (net.Listener, error) {
	if !bind.Addr().Is4() || bind.Addr().IsMulticast() || len(lanes) == 0 {
		return nil, errors.New("invalid TCP benchmark address")
	}
	if identity == nil || identity.ClientAuth != tls.RequireAndVerifyClientCert || identity.ClientCAs == nil ||
		identity.VerifyConnection == nil || identity.GetConfigForClient == nil {
		return nil, errors.New("paired device and source filter required")
	}
	l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(bind))
	if err != nil {
		return nil, err
	}
	cfg := identity.Clone()
	cfg.MinVersion = tls.VersionTLS13
	cfg.SessionTicketsDisabled = true
	return tls.NewListener(&wanTCPListener{Listener: l, lanes: lanes}, cfg), nil
}

type wanTCPListener struct {
	net.Listener
	lanes map[netip.Addr]*wanDownLane
}

func (l *wanTCPListener) Accept() (net.Conn, error) {
	for {
		raw, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		src, ok := raw.RemoteAddr().(*net.TCPAddr)
		if ok {
			if lane := l.lanes[src.AddrPort().Addr().Unmap()]; lane != nil {
				return &wanDownTCP{Conn: raw, lane: lane}, nil
			}
		}
		_ = raw.Close()
	}
}

type wanDownTCP struct {
	net.Conn
	lane *wanDownLane
}

// Charge ciphertext once as it enters the TCP stack. IP/TCP headers and
// kernel retransmissions are not observable here. Reads remain uncapped.
func (c *wanDownTCP) Write(p []byte) (int, error) {
	var total int
	for len(p) != 0 {
		size := min(len(p), 16<<10)
		c.lane.mu.Lock()
		c.lane.pace(size)
		n, err := c.Conn.Write(p[:size])
		c.lane.mu.Unlock()
		total += n
		if err != nil {
			return total, err
		}
		if n != size {
			return total, io.ErrShortWrite
		}
		p = p[n:]
	}
	return total, nil
}

func TestWANTCPOnly(t *testing.T) {
	for _, cap := range []int{0, wanDownMbps} {
		t.Run(map[int]string{0: "unlimited", wanDownMbps: "paced"}[cap], func(t *testing.T) {
			client, node := gatewayTestIdentities(t)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			allow := []netip.Addr{udpLoop.Addr(), netip.MustParseAddr("127.0.0.2")}
			s, err := listenWANProfileCap(udpLoop, udpNode, node, allow, flow.NewBudget(25<<20), carrier.TCP, true, cap)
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
			if s.listener != nil || s.tcp == nil {
				t.Fatal("expected TCP only")
			}
			other := carrier.Source{IP: netip.MustParseAddr("127.0.0.3")}
			if p, err := carrier.DialTCP(ctx, other, s.Addr(), client); err == nil {
				p.Close()
				t.Fatal("unexpected source accepted")
			}
			for _, sample := range []struct{ group, dir string }{{"wired", "down"}, {"both", "down"}, {"wired", "up"}} {
				x := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true,
					Options: flow.Options{Selection: flow.Adaptive, BondingMode: "speed"}}
				for _, ip := range allow {
					x.Sources = append(x.Sources, carrier.Source{IP: ip})
					x.Transports = append(x.Transports, remoteclient.Split)
					if sample.group == "wired" {
						break
					}
				}
				r := wanTransferProfile(ctx, x, 1, sample.group, "tcp", 8, 0, sample.dir, true, "")
				t.Logf("%s %s %.2f Mbps %v", sample.group, sample.dir, r.Mbps, r.Carriers)
				if r.Error != "" || r.Bytes != r.Requested || len(r.Carriers) != len(x.Sources) {
					t.Fatal("TCP benchmark", r)
				}
				for _, c := range r.Carriers {
					if c != "tls" {
						t.Fatal("not TLS", c)
					}
				}
				if cap > 0 && sample.dir == "down" && r.Mbps > float64(cap*len(x.Sources))*1.02 {
					t.Fatal("downlink exceeded TCP allowance")
				}
			}
		})
	}
}
