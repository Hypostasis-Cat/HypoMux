// hypomux-mpbench runs isolated multipath experiments. Only the explicit
// proxy subcommand can expose an authenticated loopback SOCKS listener.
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
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "mpbench:", err)
		os.Exit(1)
	}
}

type config struct {
	request                    mpbench.Request
	dir, peer, node, sources   string
	plan, exit                 string
	count, chunk               int
	selection                  string
	nodeUp, nodeDown, input    int64
	pathPace, sharedDown       int64
	upRate, downRate, rtt, cut string
	loss, jitter, cutDirection string
	seed                       uint64
	throttle                   int64
	after, outage, timeout     time.Duration
}

func run(parent context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: hypomux-mpbench init | self | run | matrix | proxy (add -h for flags)")
	}
	if args[0] == "proxy" {
		return proxy(parent, args[1:], os.Stdin, out)
	}
	if args[0] == "matrix" {
		return matrix(parent, args[1:], out)
	}
	var c config
	fs := flag.NewFlagSet("mpbench "+args[0], flag.ContinueOnError)
	if args[0] == "init" || args[0] == "run" {
		fs.StringVar(&c.dir, "identity", "", "device identity directory")
	}
	switch args[0] {
	case "init":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("unexpected argument")
		}
		fp, err := identity.Generate(c.dir, false)
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]string{"public": identity.Certificate, "sha256": fp})
	case "self":
		fs.IntVar(&c.count, "paths", 2, "number of simulated paths, 1..4")
		fs.Int64Var(&c.pathPace, "path-kbps", 0, "sender DATA rate per path in both directions, 0 unlimited")
		fs.Int64Var(&c.sharedDown, "shared-down-kbps", 0, "one emulated UDP downlink for all paths, 0 disabled")
		fs.Int64Var(&c.nodeUp, "node-up-kbps", 0, "shared node upload budget to clients, 0 unlimited")
		fs.Int64Var(&c.nodeDown, "node-down-kbps", 0, "shared node download budget from clients, 0 unlimited")
	case "run":
		fs.StringVar(&c.plan, "plan", "", "fixed multi-node lab plan (JSON)")
		fs.StringVar(&c.exit, "exit", "", "remote exit ID from -plan")
		fs.StringVar(&c.peer, "peer", "", "paired node public identity.pem")
		fs.StringVar(&c.node, "node", "", "node IPv4:port (literal only)")
		fs.StringVar(&c.sources, "sources", "", "comma-separated interfaceIndex@sourceIPv4, one per path. Use 0@127.0.0.1 for loopback")
	default:
		return errors.New("expected init, self, run, matrix or proxy")
	}
	fs.Uint64Var(&c.request.Up, "up", 1<<20, "bytes uploaded on one TCP socket")
	fs.Uint64Var(&c.request.Down, "down", 0, "bytes downloaded on the same socket")
	fs.DurationVar(&c.request.Warmup, "warmup", 0, "receiver warmup excluded from goodput")
	fs.DurationVar(&c.request.Measure, "measure", 0, "receiver measurement interval, 0 through end")
	fs.DurationVar(&c.timeout, "timeout", 2*time.Minute, "absolute test timeout")
	fs.IntVar(&c.chunk, "chunk", 16<<10, "maximum TCP read per DATA frame")
	fs.StringVar(&c.selection, "scheduler", "balanced", "sender scheduler: balanced, eta or adaptive")
	fs.Int64Var(&c.input, "input-kbps", 0, "pace the application upload before scheduling, 0 unlimited")
	fs.StringVar(&c.upRate, "kbps", "20000", "per-path UDP cap in kbit/s, a single value or comma list, 0 disables shaping")
	fs.StringVar(&c.downRate, "down-kbps", "", "separate receive caps (defaults to -kbps)")
	fs.StringVar(&c.rtt, "rtt", "0s", "added RTT per path: duration or comma list")
	fs.StringVar(&c.loss, "loss-ppm", "0", "packet loss per million, 0..100000, one or per path")
	fs.StringVar(&c.jitter, "jitter", "0s", "maximum additional per-datagram delay per direction, 0..100ms, one or per path")
	fs.Uint64Var(&c.seed, "seed", 1, "random impairment seed")
	fs.StringVar(&c.cut, "cut", "", "temporarily impair these 1-based paths, comma-separated")
	fs.StringVar(&c.cutDirection, "cut-direction", "both", "black hole direction at client: both, up, down")
	fs.Int64Var(&c.throttle, "throttle-kbps", 0, "during -cut lower both caps instead of dropping packets")
	fs.DurationVar(&c.after, "after", time.Second, "time from CONNECT until the outage")
	fs.DurationVar(&c.outage, "outage", 3*time.Second, "black-hole duration")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected argument")
	}
	if err := c.request.Validate(); err != nil {
		return err
	}
	if c.timeout <= 0 || c.timeout > 20*time.Minute || c.chunk < 1 || c.chunk > wire.MaxData {
		return errors.New("invalid timeout or chunk size")
	}
	ctx, cancel := context.WithTimeout(parent, c.timeout)
	defer cancel()
	remote := args[0] == "run"
	var exit remoteclient.Exit
	if remote && (c.plan != "" || c.exit != "") {
		if c.plan == "" || c.exit == "" || c.dir != "" || c.peer != "" || c.node != "" || c.sources != "" {
			return errors.New("use -plan and -exit together, without node or source overrides")
		}
		var err error
		exit, err = remoteclient.LoadExit(c.plan, c.exit, mpbench.Service)
		if err != nil {
			return err
		}
		c.count = len(exit.Sources)
	} else if remote {
		var err error
		exit.Node, err = netip.ParseAddrPort(c.node)
		if err != nil {
			return errors.New("literal IPv4 node required")
		}
		exit.Service = mpbench.Service
		exit.Identity, err = identity.Load(c.dir, c.peer, false)
		if err != nil {
			return err
		}
		for _, entry := range strings.Split(c.sources, ",") {
			num, ip, ok := strings.Cut(entry, "@")
			i, ie := strconv.Atoi(num)
			a, ae := netip.ParseAddr(ip)
			if !ok || ie != nil || ae != nil || i < 0 {
				return errors.New("expected interfaceIndex@sourceIPv4")
			}
			exit.Sources = append(exit.Sources, carrier.Source{Index: i, IP: a})
		}
		if err := exit.Validate(); err != nil {
			return err
		}
		c.count = len(exit.Sources)
	}
	links, err := c.links()
	if err != nil {
		return err
	}
	var result mpbench.Result
	var injected atomic.Bool
	var restored atomic.Bool
	var stopFault context.CancelFunc
	faultCtx, stopFault := context.WithCancel(ctx)
	defer stopFault()
	cut := map[int]bool{}
	mask := map[string]uint32{"both": mpbench.Upstream | mpbench.Downstream, "up": mpbench.Upstream, "down": mpbench.Downstream}[c.cutDirection]
	if mask == 0 || c.throttle < 0 || c.throttle > 1000000 || (c.cut == "" && (c.throttle != 0 || c.cutDirection != "both")) || (c.throttle != 0 && c.cutDirection != "both") {
		return errors.New("invalid fault settings")
	}
	if c.cut != "" {
		if c.after < 0 || c.outage <= 0 {
			return errors.New("invalid fault timing")
		}
		for _, s := range strings.Split(c.cut, ",") {
			i, err := strconv.Atoi(s)
			if err != nil || i < 1 || i > len(links) || cut[i-1] {
				return errors.New("invalid cut path")
			}
			cut[i-1] = true
		}
	}
	start := func() {
		if len(cut) == 0 {
			return
		}
		go func() {
			select {
			case <-faultCtx.Done():
				return
			case <-time.After(c.after):
			}
			for i := range cut {
				if c.throttle == 0 {
					links[i].Outage.Store(mask)
				} else {
					links[i].ThrottleKbps.Store(c.throttle)
				}
			}
			injected.Store(true)
			select {
			case <-faultCtx.Done():
				return
			case <-time.After(c.outage):
			}
			for i := range cut {
				links[i].Outage.Store(0)
				links[i].ThrottleKbps.Store(0)
			}
			restored.Store(true)
		}()
	}
	if c.selection != "balanced" && c.selection != "eta" && c.selection != "adaptive" {
		return errors.New("invalid scheduler")
	}
	opt := flow.Options{Chunk: c.chunk, Selection: flow.Selection(c.selection)}
	if c.input < 0 || c.input > 1000000 {
		return errors.New("invalid input rate")
	}
	opt.ReadLimit = flow.NewLimit(c.input)
	if remote {
		exit.Options = opt
		for i, l := range links {
			if l != nil {
				exit.Wrap[i] = l.Wrapper()
			}
		}
		result, err = mpbench.Run(ctx, exit, c.request, start)
	} else {
		if c.nodeUp < 0 || c.nodeUp > 1000000 || c.nodeDown < 0 || c.nodeDown > 1000000 ||
			c.pathPace < 0 || c.pathPace > 1000000 || c.sharedDown < 0 || c.sharedDown > 1000000 {
			return errors.New("invalid node rate")
		}
		shared := &mpbench.SharedLink{Kbps: c.sharedDown}
		for i := range links {
			opt.Rate[i] = 125 * c.pathPace
			if c.sharedDown > 0 {
				if links[i] == nil {
					links[i] = &mpbench.Link{}
				}
				links[i].SharedDown = shared
			}
		}
		node := opt
		node.ReadLimit = flow.NewLimit(c.nodeUp)
		node.WriteLimit = flow.NewLimit(c.nodeDown)
		result, err = mpbench.Local(ctx, mpbench.LocalConfig{Links: links, Client: opt, Node: node, Started: start}, c.request)
	}
	if err != nil {
		return err
	}
	if len(cut) > 0 && (!injected.Load() || !restored.Load()) {
		return errors.New("transfer ended before the requested outage completed")
	}
	var drops []uint64
	var impairments []mpbench.Impairments
	for _, l := range links {
		var n uint64
		if l != nil {
			n = l.Drops.Load()
		}
		drops = append(drops, n)
		impairments = append(impairments, l.Report())
	}
	for i := range cut {
		m := impairments[i]
		if c.throttle != 0 && m.Slowed == 0 || c.throttle == 0 && (m.CutUp+m.CutDown == 0) {
			return errors.New("requested fault did not affect a datagram")
		}
	}
	return json.NewEncoder(out).Encode(struct {
		mpbench.Result
		Mode        string                `json:"mode"`
		Drops       []uint64              `json:"emulated_drops"`
		Impairments []mpbench.Impairments `json:"impairments"`
	}{result, args[0], drops, impairments})
}

func expand(value string, n int) ([]string, error) {
	v := strings.Split(value, ",")
	if len(v) == 1 {
		for len(v) < n {
			v = append(v, v[0])
		}
	}
	if len(v) != n {
		return nil, errors.New("expected one value or exactly one for each path")
	}
	return v, nil
}
func (c config) links() ([]*mpbench.Link, error) {
	if c.count < 1 || c.count > wire.MaxPaths {
		return nil, errors.New("expected 1 to 4 paths")
	}
	if c.downRate == "" {
		c.downRate = c.upRate
	}
	u, err := expand(c.upRate, c.count)
	if err != nil {
		return nil, err
	}
	d, err := expand(c.downRate, c.count)
	if err != nil {
		return nil, err
	}
	r, err := expand(c.rtt, c.count)
	if err != nil {
		return nil, err
	}
	loss, err := expand(c.loss, c.count)
	if err != nil {
		return nil, err
	}
	jitter, err := expand(c.jitter, c.count)
	if err != nil {
		return nil, err
	}
	links := make([]*mpbench.Link, c.count)
	for i := range links {
		up, ue := strconv.ParseInt(u[i], 10, 64)
		down, de := strconv.ParseInt(d[i], 10, 64)
		delay, re := time.ParseDuration(r[i])
		if ue != nil || de != nil || re != nil || up < 0 || down < 0 || up > 1000000 || down > 1000000 || delay < 0 || delay > time.Second {
			return nil, errors.New("invalid link rate or RTT")
		}
		ppm, le := strconv.Atoi(loss[i])
		j, je := time.ParseDuration(jitter[i])
		if le != nil || ppm < 0 || ppm > 100000 || je != nil || j < 0 || j > 100*time.Millisecond {
			return nil, errors.New("invalid loss or jitter")
		}
		if up > 0 || down > 0 || delay > 0 || c.cut != "" || ppm > 0 || j > 0 {
			links[i] = &mpbench.Link{UpKbps: up, DownKbps: down, RTT: delay, LossPPM: ppm, Jitter: j, Seed: c.seed + uint64(i)}
		}
	}
	return links, nil
}
