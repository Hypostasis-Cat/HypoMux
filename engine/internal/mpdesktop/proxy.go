package mpdesktop

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

type proxyInfo struct {
	Address  string `json:"address"`
	User     string `json:"user"`
	Password string `json:"password"`
}

func serve(parent context.Context, enc *json.Encoder, exit remoteclient.Exit) int {
	return listen(parent, enc, exit, func(ctx context.Context, c *net.TCPConn, auth remoteclient.Credentials) {
		if !exit.Public && policy.PublicTarget(exit.Node.Addr(), exit.Service) != nil {
			_ = c.Close()
			return
		}
		_, _ = exit.ServeSOCKS(ctx, c, auth)
	})
}

// Report a bounded snapshot of the pinned slots. Only this goroutine writes
// stdout after the single credential response. It never blocks a data path.
func reportPaths(ctx context.Context, enc *json.Encoder, exit remoteclient.Exit) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	sample := struct {
		Paths []remoteclient.RouteSample `json:"paths"`
	}{}
	for {
		sample.Paths = exit.Samples(time.Now())
		if err := enc.Encode(sample); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// One process owns one loopback listener and one credential pair.
func listen(parent context.Context, enc *json.Encoder, exit remoteclient.Exit, handle func(context.Context, *net.TCPConn, remoteclient.Credentials)) int {
	if parent.Err() != nil {
		return fail(enc, "failed")
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return fail(enc, "unavailable")
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	var workers sync.WaitGroup
	defer func() {
		stop()
		cancel()
		_ = listener.Close()
		workers.Wait()
	}()
	auth := remoteclient.NewCredentials()
	info := &proxyInfo{Address: listener.Addr().String(), User: auth.User, Password: auth.Password}
	if enc.Encode(response{State: "listening", Proxy: info}) != nil {
		return 1
	}
	if exit.Options.Live != nil {
		workers.Go(func() {
			if reportPaths(ctx, enc, exit) != nil {
				cancel()
			}
		})
	}
	// Listening indicates local readiness. The gateway enforces its own
	// concurrency limit after authentication on each remote connection.
	slots := make(chan struct{}, 512)
	for {
		c, err := listener.AcceptTCP()
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			return 1
		}
		select {
		case slots <- struct{}{}:
			workers.Go(func() {
				defer func() { <-slots }()
				if ctx.Err() != nil {
					_ = c.Close()
					return
				}
				handle(ctx, c, auth)
			})
		default:
			_ = c.Close()
		}
	}
}
