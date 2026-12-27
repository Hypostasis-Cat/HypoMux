package remoteclient_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// The lab relay maps this service ID to a local TCP echo listener. There is
// no external dial, and the client uses the managed public SOCKS request.
var splitService = netip.MustParseAddrPort("8.8.8.8:443")

func splitFixture(t *testing.T, modes []string, configure func(*tls.Config)) *fixture {
	t.Helper()
	f := newTransportFixture(t, len(modes), flow.Options{}, splitService, carrier.TCP, configure)
	f.exit.Public, f.exit.Service, f.exit.Transports = true, netip.AddrPort{}, modes
	f.start(func(c *net.TCPConn) { _, _ = io.Copy(c, c); _ = c.CloseWrite() })
	return f
}

func splitDial(t *testing.T, f *fixture) (*net.TCPConn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(f.ctx, 2*time.Second)
	defer cancel()
	c, err := remoteclient.DialSOCKS(ctx, f.app.Addr().(*net.TCPAddr).AddrPort(), splitService, f.auth)
	if c != nil {
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	}
	return c, err
}

func TestSplitStartsBeforeSlowPathAndRecovers(t *testing.T) {
	var attempts atomic.Int32
	stalled, retrying := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(stalled) })
	defer release()
	f := splitFixture(t, []string{remoteclient.Split, remoteclient.Split}, func(cfg *tls.Config) {
		cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
			switch attempts.Add(1) {
			case 1:
				// This handshake cannot finish until the healthy path has
				// delivered an application round trip.
				<-stalled
				return nil, errors.New("interface unavailable")
			case 3:
				close(retrying)
			}
			return nil, nil
		}
	})
	c, err := splitDial(t, f)
	if err != nil {
		t.Fatal("waited for the stalled interface", err)
	}
	echo := func(data []byte) {
		t.Helper()
		if _, err := c.Write(data); err != nil {
			t.Fatal(err)
		}
		reply := make([]byte, len(data))
		if _, err := io.ReadFull(c, reply); err != nil || !bytes.Equal(reply, data) {
			t.Fatal("echo mismatch", err)
		}
	}
	echo([]byte{1})
	release()
	select {
	case <-retrying:
	case <-time.After(2 * time.Second):
		t.Fatal("missing split retry")
	}
	data := bytes.Repeat([]byte("split"), 256<<10)
	echo(data)
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if tail, err := io.ReadAll(c); err != nil || len(tail) != 0 {
		t.Fatal("unexpected tail", len(tail), err)
	}
	stats := f.verify(t, 1+len(data), 1+len(data))
	first, second := stats.Paths[0], stats.Paths[1]
	if min(first.Generation, second.Generation) != 1 || max(first.Generation, second.Generation) < 2 ||
		first.Delivered == 0 || second.Delivered == 0 || first.QUICSent+second.QUICSent != 0 {
		t.Fatal("missing recovered TLS path", stats.Paths)
	}
}

func TestSplitStartupDenied(t *testing.T) {
	for _, tc := range []struct {
		name  string
		modes []string
	}{
		{"all_down", []string{remoteclient.Split, remoteclient.Split}},
		{"mandatory_tcp", []string{carrier.TCP, remoteclient.Split}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			f := splitFixture(t, tc.modes, func(cfg *tls.Config) {
				cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
					if attempts.Add(1) == 1 || tc.name == "all_down" {
						return nil, errors.New("unavailable")
					}
					return nil, nil
				}
			})
			if _, err := splitDial(t, f); !errors.Is(err, remoteclient.ErrRefused) {
				t.Fatal("expected prompt SOCKS rejection", err)
			}
			if result := wait(t, f.client); result.err == nil || f.accepts.Load() != 0 {
				t.Fatal("unexpected target dial", result.err, f.accepts.Load())
			}
		})
	}
}

func TestSplitCancellationStopsPendingDial(t *testing.T) {
	stalled := make(chan struct{})
	defer close(stalled)
	var attempts atomic.Int32
	f := splitFixture(t, []string{remoteclient.Split, remoteclient.Split}, func(cfg *tls.Config) {
		cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
			if attempts.Add(1) == 1 {
				<-stalled
			}
			return nil, nil
		}
	})
	if _, err := splitDial(t, f); err != nil {
		t.Fatal(err)
	}
	f.cancel()
	// Bridge joins every path worker before it returns. In particular the
	// unfinished TLS handshake must not keep it alive until setup expires.
	select {
	case <-f.client:
	case <-time.After(2 * time.Second):
		t.Fatal("pending split dial survived cancellation")
	}
}

func TestSplitLostWelcomeNeverReplaysHello(t *testing.T) {
	client, server := credentials(t)
	node, err := carrier.ListenTCP(netip.AddrPortFrom(loop, 0), server)
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var hellos atomic.Int32
	done := make(chan error, 1)
	go func() {
		for range 2 {
			conn, err := node.Accept()
			if err != nil {
				done <- err
				return
			}
			_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
			frame, err := wire.Read(conn)
			conn.Close() // Drop the connection before any WELCOME.
			if err == nil && (frame.Kind == wire.Hello || frame.Kind == wire.HelloAt) {
				hellos.Add(1)
			}
		}
		done <- nil
	}()
	exit := remoteclient.Exit{Node: node.Addr().(*net.TCPAddr).AddrPort(), Public: true,
		Identity: client, Service: splitService, Sources: []carrier.Source{{IP: loop}, {IP: loop}},
		Transports: []string{remoteclient.Split, remoteclient.Split}}
	_, err = exit.Bridge(ctx, nil, func() error { t.Fatal("unexpected OPEN_OK"); return nil })
	if err == nil || ctx.Err() != nil {
		t.Fatal("lost WELCOME should fail promptly", err)
	}
	select {
	case err := <-done:
		if err != nil || hellos.Load() != 1 {
			t.Fatal("expected exactly one HELLO", hellos.Load(), err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
