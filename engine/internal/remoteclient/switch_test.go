package remoteclient

import (
	"context"
	"net"
	"net/netip"
	"path/filepath"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
)

// Feed the coordinator's advisory into a real pinned TCP tunnel. The new
// QUIC path must join the same session while the old one is still alive.
func TestAutoReviewsLivePath(t *testing.T) {
	dir := t.TempDir()
	node, dev := filepath.Join(dir, "node"), filepath.Join(dir, "device")
	for _, name := range []string{node, dev} {
		if _, err := identity.Generate(name, name == node); err != nil {
			t.Fatal(err)
		}
	}
	client, err := identity.Load(dev, filepath.Join(node, identity.Certificate), false)
	if err != nil {
		t.Fatal(err)
	}
	server, err := identity.Load(node, filepath.Join(dev, identity.Certificate), true)
	if err != nil {
		t.Fatal(err)
	}
	local := netip.MustParseAddrPort("127.0.0.1:0")
	target, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(local))
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	service := netip.MustParseAddrPort("192.0.2.12:16384")
	s, err := relay.Listen(relay.Config{Listen: local, Service: service, Target: target.Addr().(*net.TCPAddr).AddrPort(), Identity: server, Transport: carrier.Auto, Options: flow.Options{PathTimeout: 5 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	c := &connection{Exit: Exit{Service: service, Node: s.Addr(), Identity: client, Transports: []string{carrier.Auto}, Sources: []carrier.Source{{IP: local.Addr()}}, choices: new(pathChoices)}, id: 91, answers: make(chan error, 1), paths: make(chan *carrier.Path), ready: make(chan struct{})}
	c.Options.Degraded[0] = make(chan flow.Degradation, 1)
	p, err := dial(ctx, c.Sources[0], s.Addr(), client, carrier.TCP, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.bind(ctx, p, 0, 1, true); err != nil {
		t.Fatal(err)
	}
	old := c.ticket
	closed := make(chan struct{})
	go func() { defer close(closed); c.maintain(ctx, 0, p) }()
	defer func() { cancel(); <-closed }()
	select {
	case err := <-c.answers:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(c.ready)
	select {
	case first := <-c.paths:
		if first != p {
			t.Fatal("unexpected initial path")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	c.Options.Degraded[0] <- flow.Degradation{Generation: 1, Delay: 700 * time.Millisecond}
	select {
	case q := <-c.paths:
		defer q.Close()
		if q.TCP() || q.Generation != 2 || old != c.ticket || old == (wire.Ticket{}) {
			t.Fatal("not a replacement QUIC path on original session")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	target.SetDeadline(time.Now().Add(500 * time.Millisecond))
	conn, err := target.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	target.SetDeadline(time.Now().Add(100 * time.Millisecond))
	if second, err := target.AcceptTCP(); err == nil {
		second.Close()
		t.Fatal("redialed the original target")
	}
	if c.claimReview(0, time.Now()) {
		t.Fatal("repeated live probe inside cooldown")
	}
}
