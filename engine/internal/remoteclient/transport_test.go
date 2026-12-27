package remoteclient_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Exercise both directions, application half-close, path accounting and
// exactly one target connection over real loopback UDP and TCP sockets.
func TestTransportSelection(t *testing.T) {
	for _, tc := range []struct {
		name, listener string
		path           []string
		blockUDP       bool
		expect         []string
	}{
		{"tcp", "tcp", []string{"tcp"}, false, []string{"tcp"}},
		{"mixed", "auto", []string{"tcp", "quic"}, false, []string{"tcp", "quic"}},
		{"blocked", "auto", []string{"auto", "quic"}, true, []string{"tcp", "quic"}},
		{"slow_quic", "auto", []string{"auto"}, false, []string{"tcp"}},
		{"tcp_only", "tcp", []string{"auto"}, false, []string{"tcp"}},
		{"first_down", "quic", []string{"auto", "quic"}, true, []string{"", "quic"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTransportFixture(t, len(tc.path), flow.Options{Chunk: 4096}, service, tc.listener)
			f.exit.Transports = tc.path
			if tc.name == "slow_quic" {
				// QUIC can complete the handshake but carries payload much
				// slower than TCP. Testing connect success alone misses this.
				f.exit.Wrap[0] = (&mpbench.Link{DownKbps: 2200, UpKbps: 2200}).Wrapper()
			}
			if tc.blockUDP {
				var off atomic.Bool
				off.Store(true)
				f.exit.Wrap[0] = func(pc net.PacketConn) net.PacketConn { return blackhole{pc, &off} }
			}
			data := make([]byte, 2<<20+333)
			rand.Read(data)
			f.start(func(c *net.TCPConn) {
				req, err := io.ReadAll(c)
				if err == nil && bytes.Equal(req, data) {
					_, _ = c.Write(req)
				}
				_ = c.CloseWrite()
			})
			c := f.dial(t)
			if _, err := c.Write(data); err != nil {
				t.Fatal(err)
			}
			if err := c.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(c)
			if err != nil || !bytes.Equal(data, body) {
				t.Fatal("wrong reply", len(body), err)
			}
			stats := f.verify(t, len(data), len(data))
			for i, typ := range tc.expect {
				p := stats.Paths[i]
				if typ == "" {
					if p.Generation != 0 {
						t.Fatal("inactive path unexpectedly used", p)
					}
					continue
				}
				if p.Delivered == 0 || p.Received == 0 || (p.QUICSent != 0) != (typ == "quic") {
					t.Fatal(typ, p)
				}
			}
		})
	}
}

func TestAutoRejoinsOverTCPWithoutSecondTarget(t *testing.T) {
	// Start with TCP unavailable so even on slow builders we can guarantee
	// that the first authenticated path uses QUIC.
	var lostUDP atomic.Bool
	cfg := func(server *tls.Config) {
		server.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if _, tcp := hello.Conn.LocalAddr().(*net.TCPAddr); tcp && !lostUDP.Load() {
				return nil, errors.New("TCP initially unavailable")
			}
			return nil, nil
		}
	}
	f := newTransportFixture(t, 1, flow.Options{PathTimeout: 500 * time.Millisecond}, service, carrier.Auto, cfg)
	f.exit.Transports = []string{carrier.Auto}
	f.exit.Wrap[0] = func(socket net.PacketConn) net.PacketConn { return blackhole{socket, &lostUDP} }
	f.start(func(c *net.TCPConn) { _, _ = io.Copy(c, c); _ = c.CloseWrite() })
	c := f.dial(t)
	data := make([]byte, 128<<10)
	for i := range 2 {
		rand.Read(data)
		if i == 1 {
			lostUDP.Store(true)
		}
		if _, err := c.Write(data); err != nil {
			t.Fatal(err)
		}
		echo := make([]byte, len(data))
		if _, err := io.ReadFull(c, echo); err != nil || !bytes.Equal(data, echo) {
			t.Fatal("stream interrupted", i, err)
		}
	}
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(c); err != nil || len(b) != 0 {
		t.Fatal("unexpected tail", len(b), err)
	}
	stats := f.verify(t, 2*len(data), 2*len(data))
	if stats.Paths[0].Generation < 2 || stats.Paths[0].QUICSent == 0 || stats.Paths[0].Drops == 0 {
		t.Fatal("did not migrate a live QUIC flow", stats.Paths)
	}
}

func TestProbeNoDial(t *testing.T) {
	f := newTransportFixture(t, 1, flow.Options{}, service, carrier.Auto)
	f.start(func(c *net.TCPConn) {})
	for _, mode := range []string{carrier.TCP, carrier.QUIC, carrier.Auto} {
		info, err := remoteclient.Probe(f.ctx, f.exit.Sources[0], f.exit.Node, f.exit.Identity, mode, service)
		if err != nil || mode != carrier.Auto && info.Transport != mode || info.Kbps <= 0 || info.RTTMS <= 0 {
			t.Fatal(mode, info, err)
		}
		wrong := netip.AddrPortFrom(service.Addr(), service.Port()+1)
		if _, err = remoteclient.Probe(f.ctx, f.exit.Sources[0], f.exit.Node, f.exit.Identity, mode, wrong); err == nil {
			t.Fatal("unpaired target accepted", mode)
		}
	}
	other, _ := credentials(t)
	other.Certificates = f.exit.Identity.Certificates
	if _, err := remoteclient.Probe(f.ctx, f.exit.Sources[0], f.exit.Node, other, "tcp", service); err == nil {
		t.Fatal("wrong server accepted")
	}
	other, _ = credentials(t)
	unpaired := f.exit.Identity.Clone()
	unpaired.Certificates = other.Certificates
	if _, err := remoteclient.Probe(f.ctx, f.exit.Sources[0], f.exit.Node, unpaired, "tcp", service); err == nil {
		t.Fatal("unpaired device accepted")
	}
	if f.accepts.Load() != 0 {
		t.Fatal("PROBE dialed the target")
	}
}

func TestTransportRejectsDowngrade(t *testing.T) {
	f := newTransportFixture(t, 1, flow.Options{}, service, carrier.TCP)
	ctx, cancel := context.WithTimeout(f.ctx, 350*time.Millisecond)
	defer cancel()
	if _, err := remoteclient.Probe(ctx, f.exit.Sources[0], f.exit.Node, f.exit.Identity, carrier.QUIC, service); err == nil {
		t.Fatal("forced QUIC silently switched")
	}
	if _, err := remoteclient.Probe(f.ctx, f.exit.Sources[0], f.exit.Node, f.exit.Identity, "insecure", service); err == nil {
		t.Fatal("unknown transport")
	}
	unpinned := f.exit.Identity.Clone()
	unpinned.InsecureSkipVerify = true
	if _, err := carrier.DialTCP(f.ctx, f.exit.Sources[0], f.exit.Node, unpinned); err == nil {
		t.Fatal("unsafe TLS")
	}
	if _, err := carrier.DialTCP(f.ctx, carrier.Source{Index: 1, IP: loop}, f.exit.Node, f.exit.Identity); err == nil {
		t.Fatal("invalid binding")
	}
}
