package mpdesktop

import (
	"context"
	"encoding/json"
	"net"
	"sync"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

type proxyInfo struct {
	Address  string `json:"address"`
	User     string `json:"user"`
	Password string `json:"password"`
}

func serve(parent context.Context, enc *json.Encoder, exit remoteclient.Exit) int {
	return listen(parent, enc, func(ctx context.Context, c *net.TCPConn, auth remoteclient.Credentials) {
		if policy.PublicTarget(exit.Node.Addr(), exit.Service) != nil {
			_ = c.Close()
			return
		}
		_, _ = exit.ServeSOCKS(ctx, c, auth)
	})
}

// One process owns one loopback listener and one credential pair. The
// two-client limit matches the paired relay's concurrent session limit.
func listen(parent context.Context, enc *json.Encoder, handle func(context.Context, *net.TCPConn, remoteclient.Credentials)) int {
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
	// Listening only means local readiness. The authenticated fixed-target
	// CONNECT performs the actual QUIC handshake and remote OPEN.
	slots := make(chan struct{}, 2)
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
