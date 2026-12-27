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
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

var loop = netip.MustParseAddr("127.0.0.1")
var service = netip.MustParseAddrPort("192.0.2.1:7443")

func listen(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

func credentials(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	dir := t.TempDir()
	c, s := filepath.Join(dir, "device"), filepath.Join(dir, "node")
	if _, err := identity.Generate(c, false); err != nil {
		t.Fatal(err)
	}
	if _, err := identity.Generate(s, true); err != nil {
		t.Fatal(err)
	}
	client, err := identity.Load(c, filepath.Join(s, identity.Certificate), false)
	if err != nil {
		t.Fatal(err)
	}
	server, err := identity.Load(s, filepath.Join(c, identity.Certificate), true)
	if err != nil {
		t.Fatal(err)
	}
	return client, server
}

type result struct {
	stats flow.Stats
	err   error
}
type fixture struct {
	ctx            context.Context
	cancel         context.CancelFunc
	endpoint       *net.TCPListener
	app            *net.TCPListener
	auth           remoteclient.Credentials
	exit           remoteclient.Exit
	server, client chan result
	accepts        atomic.Int32
}

func newFixture(t *testing.T, count int, opts flow.Options) *fixture {
	return newFixtureFor(t, count, opts, service)
}

func newFixtureFor(t *testing.T, count int, opts flow.Options, service netip.AddrPort) *fixture {
	return newTransportFixture(t, count, opts, service, "")
}

func newTransportFixture(t *testing.T, count int, opts flow.Options, service netip.AddrPort, transport string, configure ...func(*tls.Config)) *fixture {
	t.Helper()
	f := &fixture{endpoint: listen(t), app: listen(t), auth: remoteclient.NewCredentials(), server: make(chan result, 12), client: make(chan result, 12)}
	f.ctx, f.cancel = context.WithTimeout(t.Context(), 20*time.Second)
	client, server := credentials(t)
	for _, change := range configure {
		change(server)
	}
	n, err := relay.Listen(relay.Config{
		Transport: transport,
		Listen:    netip.AddrPortFrom(loop, 0), Identity: server, Service: service, Target: f.endpoint.Addr().(*net.TCPAddr).AddrPort(), Options: opts,
		Result: func(s flow.Stats, e error) { f.server <- result{s, e} },
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- n.Serve(f.ctx) }()
	t.Cleanup(func() {
		f.cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("relay shutdown blocked")
		}
	})
	f.exit = remoteclient.Exit{Identity: client, Node: n.Addr(), Service: service, Options: opts}
	for range count {
		f.exit.Sources = append(f.exit.Sources, carrier.Source{IP: loop})
	}
	return f
}

func (f *fixture) start(target func(*net.TCPConn)) {
	go func() {
		for {
			c, err := f.endpoint.AcceptTCP()
			if err != nil {
				return
			}
			f.accepts.Add(1)
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(18 * time.Second))
				target(c)
			}()
		}
	}()
	go func() {
		c, err := f.app.AcceptTCP()
		if err != nil {
			return
		}
		stats, err := f.exit.ServeSOCKS(f.ctx, c, f.auth)
		f.client <- result{stats, err}
	}()
}

func (f *fixture) dial(t *testing.T) *net.TCPConn {
	t.Helper()
	c, err := remoteclient.DialSOCKS(f.ctx, f.app.Addr().(*net.TCPAddr).AddrPort(), service, f.auth)
	if err != nil {
		select {
		case result := <-f.client:
			t.Fatalf("dial: %v, bridge: %v", err, result.err)
		default:
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(17 * time.Second))
	return c
}

func wait(t *testing.T, results <-chan result) result {
	t.Helper()
	select {
	case r := <-results:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("missing result")
	}
	return result{}
}

func (f *fixture) verify(t *testing.T, up, down int) flow.Stats {
	t.Helper()
	c, s := wait(t, f.client), wait(t, f.server)
	if c.err != nil || s.err != nil || c.stats.ID == "" || c.stats.ID != s.stats.ID || f.accepts.Load() != 1 {
		t.Fatalf("client=%+v/%v server=%+v/%v accepts=%d", c.stats, c.err, s.stats, s.err, f.accepts.Load())
	}
	if c.stats.Sent != uint64(up) || c.stats.Received != uint64(down) || s.stats.Received != uint64(up) || s.stats.Sent != uint64(down) {
		t.Fatalf("accounting client=%+v server=%+v", c.stats, s.stats)
	}
	for i, p := range c.stats.Paths {
		if p.Delivered != s.stats.Paths[i].Received || p.Received != s.stats.Paths[i].Delivered {
			t.Fatal("path attribution", c.stats, s.stats)
		}
	}
	return c.stats
}

func TestRealSOCKSOneTargetAndHalfClose(t *testing.T) {
	for _, n := range []int{1, 2, 4} {
		t.Run(string(rune('0'+n)), func(t *testing.T) {
			f := newFixture(t, n, flow.Options{})
			up, down := make([]byte, 5<<20+17), make([]byte, 5<<20+137)
			rand.Read(up)
			rand.Read(down)
			f.start(func(c *net.TCPConn) {
				data, err := io.ReadAll(c)
				if err == nil && bytes.Equal(data, up) {
					_, _ = c.Write(down)
					_ = c.CloseWrite()
				}
			})
			c := f.dial(t)
			if _, err := c.Write(up); err != nil {
				t.Fatal(err)
			}
			if err := c.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(c)
			if err != nil || !bytes.Equal(b, down) {
				t.Fatal("reverse response", len(b), err)
			}
			stats := f.verify(t, len(up), len(down))
			for _, p := range stats.Paths {
				if p.Delivered == 0 || p.Received == 0 || p.Repaired != 0 {
					t.Fatal("path contribution", p)
				}
			}
		})
	}
}

func TestDenyBeforeDial(t *testing.T) {
	for _, mode := range []string{"wrong_password", "wrong_target", "wrong_device", "wrong_node", "relay_mismatch", "target_down", "bad_source"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, 2, flow.Options{})
			dest, auth := service, f.auth
			switch mode {
			case "wrong_password":
				auth = remoteclient.NewCredentials()
			case "wrong_target":
				dest = netip.MustParseAddrPort("192.0.2.2:7443")
			case "wrong_device":
				other, _ := credentials(t)
				f.exit.Identity.Certificates = other.Certificates
			case "wrong_node":
				// Keep the authorized device but pin a different server.
				other, _ := credentials(t)
				other.Certificates = f.exit.Identity.Certificates
				f.exit.Identity = other
			case "relay_mismatch":
				dest = netip.MustParseAddrPort("192.0.2.3:7443")
				f.exit.Service = dest
			case "target_down":
				f.endpoint.Close()
			case "bad_source":
				f.exit.Sources[1] = carrier.Source{IP: netip.MustParseAddr("192.0.2.55")}
			}
			f.start(func(c *net.TCPConn) {})
			c, err := remoteclient.DialSOCKS(f.ctx, f.app.Addr().(*net.TCPAddr).AddrPort(), dest, auth)
			if c != nil {
				c.Close()
			}
			if err == nil || wait(t, f.client).err == nil || f.accepts.Load() != 0 {
				t.Fatal("unexpected connection", err, f.accepts.Load())
			}
		})
	}
}

// The UDP socket consumes packets but delivers none in either direction.
// This is an actual QUIC black hole, not a callback faking path loss.
type blackhole struct {
	net.PacketConn
	off *atomic.Bool
}

func (s blackhole) SetReadBuffer(n int) error  { return s.PacketConn.(*net.UDPConn).SetReadBuffer(n) }
func (s blackhole) SetWriteBuffer(n int) error { return s.PacketConn.(*net.UDPConn).SetWriteBuffer(n) }

func (s blackhole) WriteTo(p []byte, a net.Addr) (int, error) {
	if s.off.Load() {
		return len(p), nil
	}
	return s.PacketConn.WriteTo(p, a)
}
func (s blackhole) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, a, err := s.PacketConn.ReadFrom(p)
		if err != nil || !s.off.Load() {
			return n, a, err
		}
	}
}

func TestBlackholeAndRejoin(t *testing.T) {
	for _, all := range []bool{false, true} {
		name := "one"
		if all {
			name = "all"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, 2, flow.Options{PathTimeout: 500 * time.Millisecond, Grace: 6 * time.Second, Chunk: 4096})
			var off atomic.Bool
			f.exit.Wrap[0] = func(pc net.PacketConn) net.PacketConn { return blackhole{pc, &off} }
			if all {
				f.exit.Wrap[1] = f.exit.Wrap[0]
			}
			f.start(func(c *net.TCPConn) { _, _ = io.Copy(c, c); _ = c.CloseWrite() })
			c := f.dial(t)
			chunk := make([]byte, 128<<10)
			rand.Read(chunk)
			transfer := func() {
				if _, err := c.Write(chunk); err != nil {
					t.Fatal(err)
				}
				got := make([]byte, len(chunk))
				if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, chunk) {
					t.Fatal("echo after path loss", err)
				}
			}
			transfer()
			off.Store(true)
			time.AfterFunc(1150*time.Millisecond, func() { off.Store(false) })
			transfer()
			deadline := time.Now().Add(3500 * time.Millisecond)
			rounds := 2
			for time.Now().Before(deadline) {
				time.Sleep(70 * time.Millisecond)
				transfer()
				rounds++
			}
			_ = c.CloseWrite()
			if b, err := io.ReadAll(c); err != nil || len(b) != 0 {
				t.Fatal("duplicate", len(b), err)
			}
			stats := f.verify(t, len(chunk)*rounds, len(chunk)*rounds)
			if stats.Paths[0].Generation < 2 || stats.Paths[0].Drops < 1 {
				t.Fatal("path did not rejoin", stats)
			}
			if all && stats.Paths[1].Generation < 2 {
				t.Fatal("second path did not rejoin", stats)
			}
		})
	}
}

func TestNoImplicitRedialAfterGrace(t *testing.T) {
	f := newFixture(t, 1, flow.Options{PathTimeout: 400 * time.Millisecond, Grace: 400 * time.Millisecond})
	var off atomic.Bool
	f.exit.Wrap[0] = func(pc net.PacketConn) net.PacketConn { return blackhole{pc, &off} }
	f.start(func(c *net.TCPConn) { _, _ = io.Copy(c, c) })
	c := f.dial(t)
	_, _ = c.Write([]byte{1})
	if _, err := io.ReadFull(c, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	off.Store(true)
	if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, io.EOF) {
		t.Fatal("expected reset", err)
	}
	if wait(t, f.server).err == nil || f.accepts.Load() != 1 {
		t.Fatal("expected expiry with one dial")
	}
}
