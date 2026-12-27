package remoteclient

import (
	"context"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
)

func TestSelectionRankingAndRecovery(t *testing.T) {
	g := &serverGroup{smart: true, members: []*candidate{{exit: Exit{Transports: []string{"tcp"}}}, {}, {}}}
	now := time.Now()
	g.tcp.quality = [4]int64{80, 24, 25}
	if got := g.order(false, now); !slices.Equal(got, []int{1, 2, 0}) {
		t.Fatal(got)
	}
	g.record(false, 2, true)
	if got := g.order(false, now); got[0] != 2 {
		t.Fatal("unnecessary churn", got)
	}
	g.members[2].active.Store(8)
	if got := g.order(false, now); got[0] != 1 {
		t.Fatal("local load ignored", got)
	}
	g.record(false, 1, false)
	if got := g.order(false, now); got[0] != 2 {
		t.Fatal("failed server preferred", got)
	}
	if got := g.order(true, now); !slices.Equal(got, []int{1, 2}) {
		t.Fatal("wrong UDP eligibility or TCP poisoned UDP", got)
	}
	g.smart = false
	g.record(false, 0, false)
	if got := g.order(false, now); got[0] != 2 {
		t.Fatal(got)
	}
	if got := g.order(false, now.Add(time.Minute)); !slices.Equal(got, []int{0, 1, 2}) {
		t.Fatal("did not restore requested order", got)
	}
	if rateScore(ProbeResult{RTTMS: 10, Kbps: 5000}) >= rateScore(ProbeResult{RTTMS: 10, Kbps: 1000}) {
		t.Fatal("sample rate ignored")
	}
}

func TestSmartRefreshCoalesces(t *testing.T) {
	g := &serverGroup{smart: true, members: []*candidate{{}, {}, {}}}
	var calls atomic.Int32
	probe := func(ctx context.Context, x Exit, udp bool) int64 { calls.Add(1); return 18 }
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() { g.refresh(t.Context(), false, probe); g.refresh(t.Context(), true, probe) })
	}
	wg.Wait()
	if calls.Load() != 6 {
		t.Fatal("unexpected probes", calls.Load())
	}
}

func TestGatewayGroupSOCKS(t *testing.T) {
	for _, udp := range []bool{false, true} {
		name := "tcp"
		if udp {
			name = "udp"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			dir := t.TempDir()
			dev, node, other := filepath.Join(dir, "dev"), filepath.Join(dir, "node"), filepath.Join(dir, "other")
			for _, d := range []string{dev, node, other} {
				if _, err := identity.Generate(d, d != dev); err != nil {
					t.Fatal(err)
				}
			}
			client, err := identity.Load(dev, filepath.Join(node, identity.Certificate), false)
			if err != nil {
				t.Fatal(err)
			}
			wrong, err := identity.Load(dev, filepath.Join(other, identity.Certificate), false)
			if err != nil {
				t.Fatal(err)
			}
			server, err := identity.Load(node, filepath.Join(dev, identity.Certificate), true)
			if err != nil {
				t.Fatal(err)
			}
			local := netip.MustParseAddrPort("127.0.0.1:0")
			// The TCP service label is mapped exclusively to a loopback listener.
			// For UDP we establish the association without sending an external datagram.
			service := netip.MustParseAddrPort("1.1.1.1:443")
			origin, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(local))
			if err != nil {
				t.Fatal(err)
			}
			defer origin.Close()
			cfg := relay.Config{Listen: local, Identity: server, Transport: carrier.Auto}
			if udp {
				cfg.Dynamic, cfg.DualStack, cfg.PublicIP = true, true, netip.MustParseAddr("9.9.9.9")
			} else {
				cfg.Service, cfg.Target = service, origin.Addr().(*net.TCPAddr).AddrPort()
				go func() {
					c, err := origin.AcceptTCP()
					if err != nil {
						return
					}
					defer c.Close()
					_ = c.SetDeadline(time.Now().Add(12 * time.Second))
					_, _ = io.Copy(c, c)
				}()
			}
			s, err := relay.Listen(cfg)
			if err != nil {
				t.Fatal(err)
			}
			stopped := make(chan error, 1)
			go func() { stopped <- s.Serve(ctx) }()
			defer func() {
				cancel()
				if err := <-stopped; err != nil {
					t.Error(err)
				}
			}()
			x := Exit{Node: s.Addr(), Public: true, DualStack: true, Identity: client, Sources: []carrier.Source{{IP: local.Addr()}}, Transports: []string{"tcp"}}
			if udp {
				x.Transports = []string{"quic"}
			}
			bad := x
			bad.Identity = wrong
			g := &serverGroup{members: []*candidate{{id: "gw_00000000000000000001", exit: bad}, {id: "gw_00000000000000000002", exit: x}}}
			bad.group = g
			bad.EnableMonitoring()
			if udp {
				g.refresh(ctx, true, probeServer)
				if g.udp.quality[0] != 0 || g.udp.quality[1] <= 0 {
					t.Fatal("unauthenticated or missing sample", g.udp.quality)
				}
			}
			for _, outage := range []bool{false, true} {
				if outage {
					g.members[1].exit.Identity = wrong
				}
				proxy, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(local))
				if err != nil {
					t.Fatal(err)
				}
				defer proxy.Close()
				auth := NewCredentials()
				done := make(chan error, 1)
				go func() {
					c, err := proxy.AcceptTCP()
					if err == nil {
						_, err = bad.ServeSOCKS(ctx, c, auth)
					}
					done <- err
				}()
				if udp {
					c, err := net.DialTimeout("tcp4", proxy.Addr().String(), time.Second)
					if err != nil {
						t.Fatal(err)
					}
					defer c.Close()
					_ = c.SetDeadline(time.Now().Add(8 * time.Second))
					req := append([]byte{5, 1, 2, 1, byte(len(auth.User))}, auth.User...)
					req = append(req, byte(len(auth.Password)))
					req = append(req, auth.Password...)
					req = append(req, 5, 3, 0, 1, 0, 0, 0, 0, 0, 0)
					if _, err = c.Write(req); err != nil {
						t.Fatal(err)
					}
					var ack [14]byte
					if _, err = io.ReadFull(c, ack[:]); err != nil || (ack[5] == 0) == outage {
						t.Fatal("unexpected association", ack, err)
					}
					c.Close()
				} else {
					c, err := DialSOCKS(ctx, proxy.Addr().(*net.TCPAddr).AddrPort(), service, auth)
					if (err == nil) == outage {
						t.Fatal("unexpected connect", err)
					}
					if c != nil {
						defer c.Close()
						_ = c.SetDeadline(time.Now().Add(3 * time.Second))
						if _, err = c.Write([]byte("probe")); err != nil {
							t.Fatal(err)
						}
						var p [5]byte
						if _, err = io.ReadFull(c, p[:]); err != nil || string(p[:]) != "probe" {
							t.Fatal("lost stream", p, err)
						}
						c.Close()
					}
				}
				select {
				case <-done:
				case <-ctx.Done():
					t.Fatal("session stuck")
				}
				rows := bad.Samples(time.Now())
				if len(rows) != 2 || rows[0].ServerID == rows[1].ServerID || g.health(udp).retry[0].IsZero() {
					t.Fatal("missing failure isolation", rows)
				}
				if !outage && g.health(udp).preferred != 1 {
					t.Fatal("backup was not used")
				}
			}
		})
	}
}
