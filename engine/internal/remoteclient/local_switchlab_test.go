//go:build switchlabtest

package remoteclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
)

var switchLoop = netip.MustParseAddrPort("127.0.0.1:0")

// This is only a label. ListenSwitchLab never dials it.
var switchLabel = netip.MustParseAddrPort("1.1.1.1:443")

// Two independent relay instances use unique identities, ports and local
// responders. Each response identifies the serving node and echoes a fresh
// challenge so the test cannot pass on a stale reply or control handshake.
type switchNode struct {
	identity  *tls.Config
	tcp       *net.TCPListener
	udp       *net.UDPConn
	tag       byte
	transport string
	addr      netip.AddrPort
	stop      context.CancelFunc
	done      chan error
	delivered atomic.Int32
}

func launchSwitchNode(t *testing.T, tag byte, transport string) (*switchNode, *candidate) {
	t.Helper()
	d := t.TempDir()
	device, node := filepath.Join(d, "device"), filepath.Join(d, "gateway")
	for _, p := range []string{device, node} {
		if _, err := identity.Generate(p, p == node); err != nil {
			t.Fatal(err)
		}
	}
	pin, err := identity.Load(device, filepath.Join(node, identity.Certificate), false)
	if err != nil {
		t.Fatal(err)
	}
	tlsServer, err := identity.Load(node, filepath.Join(device, identity.Certificate), true)
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(switchLoop))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tcp.Close() })
	udp, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(switchLoop))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udp.Close() })
	n := &switchNode{identity: tlsServer, tcp: tcp, udp: udp, tag: tag, addr: switchLoop, transport: transport}
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			c, err := tcp.AcceptTCP()
			if err != nil {
				return
			}
			workers.Go(func() {
				defer c.Close()
				var b [33]byte
				b[0] = tag
				for {
					_ = c.SetDeadline(time.Now().Add(30 * time.Second))
					if _, err := io.ReadFull(c, b[1:]); err != nil {
						return
					}
					n.delivered.Add(1)
					if _, err := c.Write(b[:]); err != nil {
						return
					}
				}
			})
		}
	})
	workers.Go(func() {
		var b [34]byte
		b[0] = tag
		for {
			size, from, err := udp.ReadFromUDPAddrPort(b[1:])
			if err != nil {
				return
			}
			if size == 32 && from.Addr().IsLoopback() {
				n.delivered.Add(1)
				_, _ = udp.WriteToUDPAddrPort(b[:33], from)
			}
		}
	})
	t.Cleanup(func() { n.shutdown(t); tcp.Close(); udp.Close(); workers.Wait() })
	n.start(t)
	return n, &candidate{id: fmt.Sprintf("gw_%020x", tag), exit: Exit{
		Node: n.addr, Identity: pin, Public: true, DualStack: true,
		Sources: []carrier.Source{{IP: switchLoop.Addr()}}, Transports: []string{transport},
	}}
}

func (n *switchNode) start(t *testing.T) {
	t.Helper()
	s, err := relay.ListenSwitchLab(n.identity, n.addr, n.tcp.Addr().(*net.TCPAddr).AddrPort(), n.udp.LocalAddr().(*net.UDPAddr).AddrPort(), n.transport)
	if err != nil {
		t.Fatal(err)
	}
	n.addr = s.Addr()
	ctx, cancel := context.WithCancel(t.Context())
	n.stop = cancel
	done := make(chan error, 1)
	n.done = done
	go func() { done <- s.Serve(ctx) }()
}

func (n *switchNode) shutdown(t *testing.T) {
	t.Helper()
	if n.stop == nil {
		return
	}
	n.stop()
	n.stop = nil
	select {
	case err := <-n.done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("relay failed to stop")
	}
}

type switchClient struct {
	net.Conn
	control net.Conn
}

func (c *switchClient) close() {
	c.Conn.Close()
	if c.control != nil {
		c.control.Close()
	}
}

func dialSwitch(ctx context.Context, addr netip.AddrPort, auth Credentials, udp bool) (*switchClient, error) {
	if !udp {
		c, err := DialSOCKS(ctx, addr, switchLabel, auth)
		if err != nil {
			return nil, err
		}
		return &switchClient{Conn: c}, nil
	}
	c, err := net.DialTimeout("tcp4", addr.String(), time.Second)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()
	c.SetDeadline(time.Now().Add(12 * time.Second))
	req := append([]byte{5, 1, 2, 1, byte(len(auth.User))}, auth.User...)
	req = append(req, byte(len(auth.Password)))
	req = append(req, auth.Password...)
	req = append(req, 5, 3, 0, 1, 0, 0, 0, 0, 0, 0)
	if _, err = c.Write(req); err != nil {
		return nil, err
	}
	var b [14]byte
	if _, err = io.ReadFull(c, b[:]); err != nil {
		return nil, err
	}
	if !bytes.Equal(b[:5], []byte{5, 2, 1, 0, 5}) {
		return nil, errSOCKS
	}
	if b[5] == 7 {
		return nil, ErrRefused
	}
	if !bytes.Equal(b[5:12], []byte{0, 0, 1, 127, 0, 0, 1}) {
		return nil, errSOCKS
	}
	port := binary.BigEndian.Uint16(b[12:])
	if port < 1024 {
		return nil, errSOCKS
	}
	s, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(switchLoop.Addr(), port)))
	if err != nil {
		return nil, err
	}
	ok = true
	return &switchClient{Conn: s, control: c}, nil
}

func (c *switchClient) exchange(t *testing.T) int {
	t.Helper()
	var prefix []byte
	if c.control != nil {
		prefix = append([]byte{0, 0, 0, 1}, wire.Target(switchLabel)...)
	}
	var challenge [32]byte
	rand.Read(challenge[:])
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(append(prefix, challenge[:]...)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(prefix)+33)
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	marker := got[len(prefix)]
	if !bytes.Equal(got[:len(prefix)], prefix) || !bytes.Equal(got[len(prefix)+1:], challenge[:]) || marker < 'A' || marker > 'B' {
		t.Fatal("unverified response")
	}
	return int(marker - 'A')
}

func TestSwitchLabTwoGateways(t *testing.T) {
	for _, mode := range []string{"ordered", "smart"} {
		for _, protocol := range []string{"tcp-quic", "udp-quic", "tcp-tls"} {
			t.Run(mode+"/"+protocol, func(t *testing.T) {
				t.Parallel()
				udp := protocol == "udp-quic"
				transport := carrier.QUIC
				if protocol == "tcp-tls" {
					transport = carrier.TCP
				}
				a, first := launchSwitchNode(t, 'A', transport)
				b, second := launchSwitchNode(t, 'B', transport)
				nodes := [2]*switchNode{a, b}
				if a.addr == b.addr || bytes.Equal(a.identity.Certificates[0].Certificate[0], b.identity.Certificates[0].Certificate[0]) {
					t.Fatal("gateways must be independent")
				}
				e := first.exit
				e.group = &serverGroup{smart: mode == "smart", members: []*candidate{first, second}}
				if err := e.ApplyRouteApproval("11"); err != nil {
					t.Fatal(err)
				}
				e.EnableMonitoring()
				ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
				l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(switchLoop))
				if err != nil {
					cancel()
					t.Fatal(err)
				}
				addr := l.Addr().(*net.TCPAddr).AddrPort()
				auth := NewCredentials()
				var workers sync.WaitGroup
				workers.Go(func() {
					for {
						c, err := l.AcceptTCP()
						if err != nil {
							return
						}
						workers.Go(func() { _, _ = e.ServeSOCKS(ctx, c, auth) })
					}
				})
				defer func() { cancel(); l.Close(); workers.Wait() }()
				open := func(stage string) (*switchClient, int) {
					t.Helper()
					start := time.Now()
					c, err := dialSwitch(ctx, addr, auth, udp)
					if err != nil {
						t.Fatalf("%s: %v", stage, err)
					}
					t.Cleanup(c.close)
					index := c.exchange(t)
					elapsed := time.Since(start)
					h := e.group.health(udp)
					h.mu.Lock()
					preferred, quality := h.preferred, h.quality
					h.mu.Unlock()
					if preferred != index {
						t.Fatal("response disagrees with actual selected candidate")
					}
					t.Logf("%s/%s %s node=%c first_reply_ms=%.2f scores=[%d,%d]", mode, protocol, stage, nodes[index].tag, float64(elapsed)/1e6, quality[0], quality[1])
					return c, index
				}
				original, primary := open("healthy")
				if mode == "ordered" && primary != 0 {
					t.Fatal("did not prefer primary")
				}
				if mode == "smart" {
					h := e.group.health(udp)
					h.mu.Lock()
					quality := h.quality
					h.mu.Unlock()
					if quality[primary] <= 0 {
						t.Fatal("smart selection did not authenticate chosen peer")
					}
				}
				nodes[primary].shutdown(t)
				standby := 1 - primary
				backup, selected := open("after_shutdown")
				if selected != standby {
					t.Fatal("no takeover")
				}
				original.close()
				again, selected := open("warm_backup")
				again.close()
				if selected != standby {
					t.Fatal("preference lost")
				}
				if mode == "ordered" {
					nodes[primary].start(t)
					select {
					case <-time.After(8200 * time.Millisecond):
					case <-ctx.Done():
						t.Fatal("recovery deadline")
					}
					fresh, idx := open("restored")
					fresh.close()
					if idx != primary || backup.exchange(t) != standby {
						t.Fatal("wrong recovery or migrated established connection")
					}
					nodes[primary].shutdown(t)
				}
				backup.close()
				nodes[standby].shutdown(t)
				start := time.Now()
				rejected, err := dialSwitch(ctx, addr, auth, udp)
				if rejected != nil {
					rejected.close()
					t.Fatal("all down accepted")
				}
				if !errors.Is(err, ErrRefused) {
					t.Fatal("expected a SOCKS refusal", err)
				}
				want := [2]int32{1, 2}
				if mode == "ordered" {
					want = [2]int32{2, 3}
				}
				got := [2]int32{nodes[primary].delivered.Load(), nodes[standby].delivered.Load()}
				if got != want {
					t.Fatal("application data replay or missing", got, want)
				}
				t.Logf("%s/%s all_down rejected_ms=%.2f verified_transactions=%d", mode, protocol, float64(time.Since(start))/1e6, got[0]+got[1])
			})
		}
	}
}
