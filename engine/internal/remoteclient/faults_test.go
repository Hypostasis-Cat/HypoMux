package remoteclient_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func TestOpenRetryBeforeReady(t *testing.T) {
	f := newFixture(t, 2, flow.Options{})
	banner := []byte("first bytes")
	f.start(func(c *net.TCPConn) {
		_, _ = c.Write(banner)
		_, _ = io.Copy(io.Discard, c)
	})
	const id = 77
	var ticket wire.Ticket
	path := func(index int) *carrier.Path {
		t.Helper()
		p, err := carrier.Dial(f.ctx, f.exit.Sources[index], f.exit.Node, f.exit.Identity, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		if err = p.Deadline(time.Now().Add(4 * time.Second)); err != nil {
			t.Fatal(err)
		}
		req, ack := wire.Frame{Kind: wire.Hello, Flow: id, Body: []byte{2}}, wire.Welcome
		if index == 1 {
			req, ack = wire.Frame{Kind: wire.Join, Flow: id, Body: ticket.JoinBody(1, 1)}, wire.JoinOK
		}
		if err = req.Write(p.Control); err != nil {
			t.Fatal(err)
		}
		message, err := wire.Expect(p.Control, ack, id)
		if err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			copy(ticket[:], message)
		}
		if err = (wire.Frame{Kind: wire.Bind, Flow: id, Body: []byte{byte(index)}}).Write(p.Data); err != nil {
			t.Fatal(err)
		}
		if err = (wire.Frame{Kind: wire.Open, Flow: id, Body: wire.Target(service)}).Write(p.Control); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The target sends a banner as soon as TCP is established. No path
	// may release its bytes before SOCKS success has been acknowledged.
	first := path(0)
	if _, err := wire.Expect(first.Control, wire.OpenOK, id); err != nil {
		t.Fatal(err)
	}
	if err := first.Data.SetReadDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var timeout net.Error
	if n, err := first.Data.Read(make([]byte, 1)); n != 0 || !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatal("data before READY", n, err)
	}
	first.Close()
	next := path(1)
	if _, err := wire.Expect(next.Control, wire.OpenOK, id); err != nil {
		t.Fatal(err)
	}
	if err := (wire.Frame{Kind: wire.Ready, Flow: id}).Write(next.Control); err != nil {
		t.Fatal(err)
	}
	offset, b, err := wire.ReadData(next.Data, id)
	if err != nil || offset != 0 || !bytes.Equal(b, banner) || f.accepts.Load() != 1 {
		t.Fatal("OPEN retry", offset, err, f.accepts.Load())
	}
}

func TestSlowTargetDoesNotBlockReverseTraffic(t *testing.T) {
	// Pin a slow drain rate independent of platform-specific loopback
	// send buffer sizing. Pause the receiving application as well.
	f := newFixture(t, 2, flow.Options{WriteLimit: flow.NewLimit(16000)})
	f.exit.Options.WriteLimit = nil
	data := bytes.Repeat([]byte("abcdefgh01234567"), 524288)
	release := make(chan struct{})
	ready := make(chan struct{})
	received := make(chan bool, 1)
	f.start(func(c *net.TCPConn) {
		select {
		case <-ready:
		case <-f.ctx.Done():
			return
		}
		if _, err := c.Write([]byte("ok")); err != nil {
			return
		}
		select {
		case <-release:
		case <-f.ctx.Done():
			return
		}
		b, err := io.ReadAll(c)
		received <- err == nil && bytes.Equal(data, b)
		_ = c.CloseWrite()
	})
	c := f.dial(t)
	if err := c.SetWriteBuffer(128 << 10); err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	go func() {
		_, err := c.Write(data)
		if err == nil {
			err = c.CloseWrite()
		}
		sent <- err
	}()
	// A downstream pause lasts longer than one heartbeat timeout.
	time.Sleep(1100 * time.Millisecond)
	// Kernel buffers may already have accepted the application write.
	// Check actual committed credit and the target's receipt instead.
	select {
	case <-received:
		t.Fatal("upload drained during pause")
	default:
	}
	close(ready)
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(c, reply); err != nil || string(reply) != "ok" {
		t.Fatal("reverse path blocked", err)
	}
	close(release)
	_ = c.SetReadDeadline(time.Now().Add(12 * time.Second))
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(c); err != nil || len(b) != 0 || !<-received {
		t.Fatal("forward corruption", err)
	}
	s := f.verify(t, len(data), 2)
	if s.SendPeak < wire.Window/2 || s.SendPeak > wire.Window || s.Paths[0].Generation != 1 || s.Paths[1].Generation != 1 {
		t.Fatal("window or heartbeat invariant", s)
	}
}

func TestQuotaResetsInsteadOfTruncating(t *testing.T) {
	b := flow.NewBudget(1024)
	f := newFixture(t, 2, flow.Options{Budget: b})
	f.exit.Options.Budget = nil // the shared limit belongs only to the node
	var received atomic.Int64
	f.start(func(c *net.TCPConn) {
		n, _ := io.Copy(io.Discard, c)
		received.Store(n)
	})
	c := f.dial(t)
	_, _ = c.Write(make([]byte, 64<<10))
	_ = c.CloseWrite()
	if _, err := io.ReadAll(c); err == nil {
		t.Fatal("over-quota stream appeared complete")
	}
	if r := wait(t, f.server); !errors.Is(r.err, flow.ErrQuota) {
		t.Fatal("unexpected quota result", r.err)
	}
	if b.Used() > 1024 || received.Load() > 1024 || f.accepts.Load() != 1 {
		t.Fatal("quota exceeded", b.Used(), received.Load(), f.accepts.Load())
	}
}

func TestRestartRejectsOriginalTicket(t *testing.T) {
	device, node := credentials(t)
	target := listen(t)
	app := listen(t)
	auth := remoteclient.NewCredentials()
	var accepted atomic.Int32
	go func() {
		for {
			socket, err := target.AcceptTCP()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func() { defer socket.Close(); _, _ = io.Copy(socket, socket) }()
		}
	}()
	opts := flow.Options{Grace: 1200 * time.Millisecond, PathTimeout: 500 * time.Millisecond}
	cfg := relay.Config{Identity: node, Listen: netip.AddrPortFrom(loop, 0), Target: target.Addr().(*net.TCPAddr).AddrPort(), Service: service, Options: opts}
	start := func() (netip.AddrPort, func()) {
		t.Helper()
		server, err := relay.Listen(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		stopped := make(chan error, 1)
		go func() { stopped <- server.Serve(ctx) }()
		return server.Addr(), func() {
			cancel()
			select {
			case err := <-stopped:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("restart blocked")
			}
		}
	}
	endpoint, shutdown := start()
	exit := remoteclient.Exit{Identity: device, Node: endpoint, Service: service, Sources: []carrier.Source{{IP: loop}}, Options: opts}
	done := make(chan error, 1)
	go func() {
		c, err := app.AcceptTCP()
		if err == nil {
			_, err = exit.ServeSOCKS(t.Context(), c, auth)
		}
		done <- err
	}()
	c, err := remoteclient.DialSOCKS(t.Context(), app.Addr().(*net.TCPAddr).AddrPort(), service, auth)
	if err != nil {
		shutdown()
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(6 * time.Second))
	if _, err = c.Write([]byte{7}); err != nil {
		shutdown()
		t.Fatal(err)
	}
	var b [1]byte
	if _, err = io.ReadFull(c, b[:]); err != nil || b[0] != 7 {
		shutdown()
		t.Fatal("initial exchange", err)
	}
	shutdown()
	cfg.Listen = endpoint
	_, stop := start()
	defer stop()
	if _, err = c.Read(b[:]); err == nil || errors.Is(err, io.EOF) {
		t.Fatal("expected explicit reset", err)
	}
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("restart succeeded")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("client stuck after node restart")
	}
	if accepted.Load() != 1 {
		t.Fatal("session silently replayed", accepted.Load())
	}
}
