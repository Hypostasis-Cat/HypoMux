// hypomux-server is a paired gateway. It has no public SOCKS, shell, DNS
// or administrative network endpoint.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
)

// Set by the public gateway packager. Private builds can still use the
// original setup command without a desktop release pin.
var releaseVersion = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "hypomux-server:", err)
		os.Exit(1)
	}
}

func run(parent context.Context, args []string, out io.Writer) error {
	if len(args) == 1 && (args[0] == "version" || args[0] == "--version") {
		_, err := fmt.Fprintln(out, releaseVersion)
		return err
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(out, "Gateway: hypomux-server version | setup | profile | approve | gateway (add -h for flags)")
		fmt.Fprintln(out, "Lab:     hypomux-server init | serve | forward")
		if len(args) == 0 {
			return errors.New("command required")
		}
		return nil
	}
	switch args[0] {
	case "setup", "profile", "approve", "gateway":
		return gatewayCommand(parent, args, out)
	case "init", "serve", "forward":
	default:
		return errors.New("unknown command, see hypomux-server -h")
	}
	fs := flag.NewFlagSet("hypomux-server "+args[0], flag.ContinueOnError)
	dir := fs.String("identity", "", "node identity directory")
	if args[0] == "init" {
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("unexpected argument")
		}
		fp, err := identity.Generate(*dir, true)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]string{"public": identity.Certificate, "sha256": fp})
	}
	forward := args[0] == "forward"
	var nodeIP, origin string
	var udpSendBudget uint64
	if forward {
		fs.StringVar(&nodeIP, "node-ip", "", "public IPv4 of this node, including when behind NAT")
		fs.StringVar(&origin, "target", "", "one operator-approved public IPv4:TCP port")
	} else {
		fs.Uint64Var(&udpSendBudget, "udp-send-budget", 0, "server UDP payload bytes including handshake and retransmissions, 0 unlimited")
	}
	peer := fs.String("peer", "", "paired device public identity.pem")
	addr := fs.String("listen", "127.0.0.1:7443", "IPv4:UDP port")
	life := fs.Duration("lifetime", 5*time.Minute, "hard stop after this interval, 1s..1h")
	budget := fs.Uint64("budget", 64<<20, "cumulative application bytes, both directions")
	rate := fs.Int64("kbps", 1000, "per-path server payload rate in kbit/s")
	chunk := fs.Int("chunk", 16<<10, "maximum TCP read per server DATA frame, in bytes")
	nodeUp := fs.Int64("node-up-kbps", 2000, "node upload budget shared across all paths and flows, kbit/s")
	nodeDown := fs.Int64("node-down-kbps", 2000, "node download budget shared across all paths and flows, kbit/s")
	selection := fs.String("scheduler", "balanced", "node sender scheduler: balanced, eta or adaptive")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected argument")
	}
	listen, err := netip.ParseAddrPort(*addr)
	if err != nil || !listen.Addr().Is4() || listen.Port() < 1024 && listen.Port() != 0 {
		return errors.New("expected unprivileged IPv4 listen address")
	}
	if *budget == 0 || *budget > 4<<30 || *life < time.Second || *life > time.Hour || *rate < 64 || *rate > 1000000 {
		return errors.New("invalid lab limits")
	}
	if *chunk < 1 || *chunk > wire.MaxData {
		return fmt.Errorf("invalid server chunk size: expected 1..%d bytes", wire.MaxData)
	}
	var cfg relay.Config
	if forward {
		cfg.PublicIP, err = netip.ParseAddr(nodeIP)
		if err != nil {
			return policy.ErrTarget
		}
		cfg.Target, err = netip.ParseAddrPort(origin)
		if err != nil || policy.PublicTarget(cfg.PublicIP, cfg.Target) != nil {
			return policy.ErrTarget
		}
		cfg.Service = cfg.Target
	}
	if *nodeUp < 64 || *nodeUp > 1000000 || *nodeDown < 64 || *nodeDown > 1000000 {
		return errors.New("invalid shared node limits")
	}
	cfg.Options = nodeOptions(*nodeUp, *nodeDown, *rate, flow.Selection(*selection), forward, *budget)
	cfg.Options.Chunk = *chunk
	if err = cfg.Options.Validate(); err != nil {
		return err
	}
	cfg.Identity, err = identity.Load(*dir, *peer, true)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	log := func(event string, fields any) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(out).Encode(map[string]any{"event": event, "data": fields})
	}
	cfg.Listen, cfg.Lifetime, cfg.MaxSessions = listen, *life, 2
	cfg.Result = func(s flow.Stats, e error) { log("flow", map[string]any{"ok": e == nil, "transport": s}) }
	ctx, cancel := context.WithTimeout(parent, *life)
	defer cancel()
	done := make(chan error, 2)
	var synthetic *mpbench.Target
	if !forward {
		cfg.UDPSendBudget = carrier.NewSendBudget(udpSendBudget, cancel)
		synthetic, err = mpbench.ListenTarget(*budget)
		if err != nil {
			return err
		}
		defer synthetic.Close()
		synthetic.Record = func(a mpbench.Acceptance) { log("target", a) }
		cfg.Target, cfg.Service = synthetic.Addr(), mpbench.Service
	}
	node, err := relay.Listen(cfg)
	if err != nil {
		return err
	}
	if synthetic != nil {
		go func() { done <- synthetic.Serve(ctx) }()
	}
	go func() { done <- node.Serve(ctx) }()
	ready := map[string]any{
		"mode": args[0], "udp_port": node.Addr().Port(), "lifetime_seconds": life.Seconds(), "budget": *budget,
		"chunk_bytes": cfg.Options.Chunk, "node_up_kbps": *nodeUp, "node_down_kbps": *nodeDown, "path_kbps": *rate,
	}
	if cfg.UDPSendBudget != nil {
		ready["udp_send_budget"] = udpSendBudget
	}
	log("ready", ready)
	first := <-done
	cancel()
	if synthetic != nil {
		second := <-done
		stopped := map[string]any{"tcp_accepts": synthetic.Count(), "reserved_bytes": synthetic.Reserved()}
		if cfg.UDPSendBudget != nil {
			sent, exceeded := cfg.UDPSendBudget.Usage()
			stopped["udp_send_budget"], stopped["udp_sent_bytes"], stopped["udp_send_exceeded"] = udpSendBudget, sent, exceeded
			if exceeded {
				first = errors.Join(first, carrier.ErrSendBudget)
			}
		}
		log("stopped", stopped)
		return errors.Join(first, second)
	}
	log("stopped", map[string]any{"reserved_bytes": cfg.Options.Budget.Used()})
	return first
}

func nodeOptions(up, down, rate int64, selection flow.Selection, forward bool, budget uint64) flow.Options {
	opts := flow.Options{Selection: selection}
	if forward {
		// Both client->origin and origin->client bytes enter AND leave
		// the node. Account for the shared bottleneck exactly once.
		shared := flow.NewLimit(min(up, down))
		opts.ReadLimit, opts.WriteLimit = shared, shared
		opts.Budget = flow.NewBudget(budget)
	} else {
		// A synthetic source/sink lives on the node itself.
		opts.ReadLimit, opts.WriteLimit = flow.NewLimit(up), flow.NewLimit(down)
	}
	for i := range opts.Rate {
		opts.Rate[i] = rate * 125
	}
	return opts
}
