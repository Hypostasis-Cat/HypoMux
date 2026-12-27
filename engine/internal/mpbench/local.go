package mpbench

import (
	"context"
	"crypto/tls"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func localPair() (*tls.Config, *tls.Config, error) {
	dir, err := os.MkdirTemp("", "hypomux-mp-pair-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	d, n := filepath.Join(dir, "device"), filepath.Join(dir, "node")
	if _, err = identity.Generate(d, false); err != nil {
		return nil, nil, err
	}
	if _, err = identity.Generate(n, true); err != nil {
		return nil, nil, err
	}
	device, err := identity.Load(d, filepath.Join(n, identity.Certificate), false)
	if err != nil {
		return nil, nil, err
	}
	node, err := identity.Load(n, filepath.Join(d, identity.Certificate), true)
	return device, node, err
}

type LocalConfig struct {
	Links        []*Link
	Client, Node flow.Options
	Started      func()
}

// Local runs the real protocol on independent UDP sockets and feeds the
// relay a separate TCP target. Every component uses only IPv4 loopback.
func Local(parent context.Context, cfg LocalConfig, r Request) (Result, error) {
	if err := r.Validate(); err != nil {
		return Result{}, err
	}
	device, node, err := localPair()
	if err != nil {
		return Result{}, err
	}
	target, err := ListenTarget(r.Up + r.Down)
	if err != nil {
		return Result{}, err
	}
	defer target.Close()
	accepted := make(chan Acceptance, 8)
	relayed := make(chan ServerResult, 8)
	target.Record = func(a Acceptance) { accepted <- a }
	server, err := relay.Listen(relay.Config{
		Listen: Loopback(), Target: target.Addr(), Service: Service, Identity: node,
		MaxSessions: 1, Lifetime: 20 * time.Minute, Options: cfg.Node,
		Result: func(s flow.Stats, err error) { relayed <- ServerResult{s, err} },
	})
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan error, 2)
	go func() { done <- server.Serve(ctx) }()
	go func() { done <- target.Serve(ctx) }()
	exit := remoteclient.Exit{Identity: device, Service: Service, Node: server.Addr(), Options: cfg.Client}
	for i, l := range cfg.Links {
		if i >= len(exit.Wrap) {
			cancel()
			<-done
			<-done
			return Result{}, errors.New("too many paths")
		}
		exit.Sources = append(exit.Sources, carrier.Source{IP: Loopback().Addr()})
		if l != nil {
			exit.Wrap[i] = l.Wrapper()
		}
	}
	result, err := Run(ctx, exit, r, cfg.Started)
	if err == nil {
		err = CrossCheck(ctx, &result, accepted, relayed)
	}
	cancel()
	if err = errors.Join(err, <-done, <-done); err != nil {
		return Result{}, err
	}
	if target.Count() != 1 || target.Reserved() != r.Up+r.Down {
		return Result{}, errors.New("expected a single TCP accept with the exact budget")
	}
	return result, nil
}
