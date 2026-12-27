package mpbench

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

type Result struct {
	Transfer
	Flow  flow.Stats  `json:"transport"`
	Relay *flow.Stats `json:"relay_transport,omitempty"`
}

type bridgeResult struct {
	stats flow.Stats
	err   error
}

// Run opens a fresh authenticated loopback SOCKS listener for just this
// application. No machine-wide proxy settings or default network are used.
func Run(parent context.Context, exit remoteclient.Exit, request Request, started func()) (Result, error) {
	if err := request.Validate(); err != nil {
		return Result{}, err
	}
	if err := exit.Validate(); err != nil {
		return Result{}, err
	}
	if exit.Service != Service {
		return Result{}, errors.New("not a benchmark service")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return Result{}, err
	}
	defer listener.Close()
	result := make(chan bridgeResult, 1)
	auth := remoteclient.NewCredentials()
	go func() {
		c, err := listener.AcceptTCP()
		if err != nil {
			result <- bridgeResult{err: err}
			return
		}
		s, err := exit.ServeSOCKS(ctx, c, auth)
		result <- bridgeResult{s, err}
	}()
	c, err := remoteclient.DialSOCKS(ctx, listener.Addr().(*net.TCPAddr).AddrPort(), Service, auth)
	listener.Close()
	if err != nil {
		cancel()
		b := <-result
		return Result{}, fmt.Errorf("authenticated CONNECT: %w", errors.Join(err, b.err))
	}
	defer c.Close()
	if started != nil {
		started()
	}
	t, err := Application(ctx, c, request)
	if err != nil {
		cancel()
	}
	b := <-result
	if err != nil || b.err != nil {
		return Result{}, fmt.Errorf("transfer: %w", errors.Join(err, b.err))
	}
	if t.Upload == nil && request.Up > 0 || t.Download == nil && request.Down > 0 {
		return Result{}, errors.New("missing receipt")
	}
	var up, down uint64
	for _, p := range b.stats.Paths {
		up += p.Delivered
		down += p.Received
	}
	if up != b.stats.Sent || down != b.stats.Received || up != request.Up+uint64(binary.Size(header{})) || down != request.Down+uint64(binary.Size(receipt{})) {
		return Result{}, errors.New("transport and application byte accounting disagree")
	}
	return Result{Transfer: t, Flow: b.stats}, nil
}

func Loopback() netip.AddrPort { return netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), 0) }

type ServerResult struct {
	Stats flow.Stats
	Err   error
}

// CrossCheck is for isolated runs, where the test process can independently
// observe both sides. Remote operators correlate these same fields in JSONL.
func CrossCheck(ctx context.Context, r *Result, accepted <-chan Acceptance, relayed <-chan ServerResult) error {
	t := time.NewTimer(5 * time.Second)
	defer t.Stop()
	for accepted != nil || relayed != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return errors.New("timed out waiting for independent relay or target report")
		case a := <-accepted:
			var up, down uint64
			if r.Upload != nil {
				up = r.Upload.Bytes
			}
			if r.Download != nil {
				down = r.Download.Bytes
			}
			if !a.OK || a.Sequence != r.Accept || a.Test != r.Test || up != a.Up || down != a.Down {
				return errors.New("target did not receive exactly the expected test")
			}
			accepted = nil
		case b := <-relayed:
			if b.Err != nil {
				return b.Err
			}
			if b.Stats.ID != r.Flow.ID || b.Stats.Received != r.Flow.Sent || b.Stats.Sent != r.Flow.Received ||
				len(b.Stats.Paths) != len(r.Flow.Paths) {
				return errors.New("relay flow mismatch")
			}
			for i, p := range r.Flow.Paths {
				other := b.Stats.Paths[i]
				if p.Delivered != other.Received || p.Received != other.Delivered {
					return errors.New("relay path contribution mismatch")
				}
			}
			r.Relay = &b.Stats
			relayed = nil
		}
	}
	return nil
}
