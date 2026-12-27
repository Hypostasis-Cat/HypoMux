package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

const (
	settingsFile = "gateway.json"
	deviceFile   = "device.pem"
)

type gatewaySettings struct {
	Endpoint netip.AddrPort `json:"endpoint"`
	Target   string         `json:"target"`
}

func (s gatewaySettings) destination() (netip.AddrPort, error) {
	if s.Endpoint.Port() < 1024 || !policy.PublicNode(s.Endpoint.Addr()) {
		return netip.AddrPort{}, errors.New("expected a public IPv4 endpoint with a port from 1024 to 65535")
	}
	// Only setup defaults to public. A missing, empty or invalid value in
	// an existing gateway.json must never widen an existing authorization.
	if remoteclient.DynamicGrant(s.Target) {
		return netip.AddrPort{}, nil
	}
	target, err := netip.ParseAddrPort(s.Target)
	if err != nil || target.String() != s.Target {
		return netip.AddrPort{}, policy.ErrTarget
	}
	return target, policy.PublicTarget(s.Endpoint.Addr(), target)
}

type gatewayProfile struct {
	Version int `json:"version"`
	gatewaySettings
	Certificate string `json:"certificate"`
}

type gatewayOptions struct {
	bind, transport, scheduler string
	egress6Interface           string
	budget                     uint64
	kbps                       int64
	sessions                   int
	idle                       time.Duration
}

func gatewayCommand(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("hypomux-server "+args[0], flag.ContinueOnError)
	dir := fs.String("dir", "gateway-data", "private gateway data directory")
	var settings gatewaySettings
	var device, clientVersion string
	var opts gatewayOptions
	switch args[0] {
	case "setup":
		fs.StringVar(&clientVersion, "client-version", "", "require the matching desktop release before creating the gateway")
		fs.TextVar(&settings.Endpoint, "endpoint", netip.AddrPort{}, "public server IPv4:port (port >= 1024)")
		fs.StringVar(&settings.Target, "target", remoteclient.PublicGrant, "dual for IPv4+IPv6 TCP and bonded UDP, public for IPv4, or one IPv4:port for fixed TCP only")
	case "approve":
		fs.StringVar(&device, "device", "", "base64 of the device's public certificate PEM")
	case "gateway":
		fs.StringVar(&opts.bind, "bind", "0.0.0.0", "local IPv4 to listen on, using the paired endpoint port")
		fs.StringVar(&opts.egress6Interface, "egress6-interface", "", "dual only: IPv6 TCP/UDP egress interface name on Windows or Linux (default: system route)")
		fs.StringVar(&opts.transport, "transport", "auto", "auto (both), quic (UDP only) or tcp (TLS over TCP only)")
		fs.StringVar(&opts.scheduler, "scheduler", "adaptive", "node sender scheduler: adaptive, eta or balanced")
		fs.Uint64Var(&opts.budget, "budget", 0, "cumulative payload bytes per process, both directions (0 unlimited)")
		fs.Int64Var(&opts.kbps, "kbps", 0, "shared payload limit in kbit/s (0 disables rate limiting)")
		fs.IntVar(&opts.sessions, "sessions", relay.DefaultSessions, "concurrent TCP sessions and UDP associations (1..512)")
		fs.DurationVar(&opts.idle, "idle", relay.DefaultIdle, "close sessions without payload progress (1s..24h)")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || *dir == "" {
		return errors.New("expected a data directory and no positional arguments")
	}
	if args[0] == "setup" {
		// The wizard passes the pin only for a new deployment. Older clients
		// and existing paired gateways keep using the wire protocol checks.
		if clientVersion != "" && clientVersion != releaseVersion {
			return fmt.Errorf("client %q and gateway %q do not match. Download the matching Linux server from the desktop setup page", clientVersion, releaseVersion)
		}
		if _, err := settings.destination(); err != nil {
			return err
		}
		if _, err := identity.GenerateGateway(*dir, true); err != nil {
			return fmt.Errorf("setup needs a new directory (use profile for an existing gateway): %w", err)
		}
	}
	root, err := os.OpenRoot(*dir)
	if err != nil {
		return fmt.Errorf("open gateway directory (run setup first): %w", err)
	}
	defer root.Close()
	if args[0] == "setup" {
		raw, err := json.Marshal(settings)
		if err != nil {
			return err
		}
		if err := createFile(root, settingsFile, raw); err != nil {
			return err
		}
	} else {
		raw, err := readFile(root, settingsFile)
		if err != nil {
			return err
		}
		// Apply the same strict pairing JSON rules on both sides. In
		// particular, never let a duplicate key replace a fixed grant.
		if err := remoteclient.ValidateObject(raw); err != nil {
			return err
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&settings); err != nil {
			return err
		}
		if _, err := settings.destination(); err != nil {
			return err
		}
	}
	switch args[0] {
	case "gateway":
		cfg, err := opts.config(root, settings)
		if err != nil {
			return err
		}
		return opts.serve(ctx, cfg, out)
	case "approve":
		return approveDevice(root, device, out)
	default:
		// Only the validated public certificate leaves the node. In
		// particular, never serialize the contents of the data directory.
		cert, err := readFile(root, identity.Certificate)
		if err != nil {
			return err
		}
		if err := identity.ValidatePeer(cert, true); err != nil {
			return err
		}
		version := 1
		if settings.Target == remoteclient.PublicGrant {
			version = 2
		} else if settings.Target == remoteclient.DualGrant {
			version = 3
		}
		return json.NewEncoder(out).Encode(gatewayProfile{version, settings, string(cert)})
	}
}

func createFile(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

func readFile(root *os.Root, name string) ([]byte, error) {
	const maxSize = 64 << 10
	fi, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxSize {
		return nil, errors.New("expected a small regular gateway file")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(fi, actual) || !actual.Mode().IsRegular() {
		return nil, errors.New("gateway file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(data) > maxSize {
		return nil, errors.New("failed to read gateway file")
	}
	return data, nil
}

func approveDevice(root *os.Root, encoded string, out io.Writer) error {
	if len(encoded) == 0 || len(encoded) > 16<<10 {
		return errors.New("use approve -device with the public certificate from the desktop")
	}
	cert, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.StdEncoding.EncodeToString(cert) != encoded {
		return errors.New("expected a single base64 device certificate")
	}
	if err := identity.ValidatePeer(cert, false); err != nil {
		return err
	}
	// A repeated approval is safe, an implicit change of principal is not.
	if err := createFile(root, deviceFile, cert); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		existing, err := readFile(root, deviceFile)
		if err != nil || !bytes.Equal(existing, cert) {
			return errors.New("another device is already paired; stop this gateway and use setup with a new directory")
		}
	}
	block, _ := pem.Decode(bytes.TrimSpace(cert))
	return json.NewEncoder(out).Encode(map[string]any{
		"event": "approved", "device_sha256": fmt.Sprintf("%x", sha256.Sum256(block.Bytes)),
	})
}

func (opts gatewayOptions) config(root *os.Root, settings gatewaySettings) (relay.Config, error) {
	var cfg relay.Config
	ip, err := netip.ParseAddr(opts.bind)
	if err != nil || !ip.Is4() || !(ip.IsGlobalUnicast() || ip.IsUnspecified() || ip.IsLoopback()) {
		return cfg, errors.New("expected an IPv4 listen address")
	}
	if opts.transport != "tcp" && opts.transport != "quic" && opts.transport != "auto" {
		return cfg, errors.New("transport must be auto, tcp or quic")
	}
	if opts.kbps < 0 || opts.kbps > 10000000 {
		return cfg, errors.New("kbps must be 0..10000000")
	}
	if opts.sessions < 1 || opts.sessions > relay.MaxSessions || opts.idle < time.Second || opts.idle > 24*time.Hour {
		return cfg, errors.New("sessions must be 1..512 and idle must be 1s..24h")
	}
	target, err := settings.destination()
	if err != nil {
		return cfg, err
	}
	cfg.Listen = netip.AddrPortFrom(ip, settings.Endpoint.Port())
	cfg.PublicIP = settings.Endpoint.Addr()
	cfg.Dynamic = remoteclient.DynamicGrant(settings.Target)
	cfg.DualStack = settings.Target == remoteclient.DualGrant
	cfg.Egress6Interface = opts.egress6Interface
	cfg.Target, cfg.Service = target, target
	cfg.Transport = opts.transport
	cfg.MaxSessions = opts.sessions
	cfg.Options = nodeOptions(opts.kbps, opts.kbps, 0, flow.Selection(opts.scheduler), true, opts.budget)
	cfg.Options.IdleTimeout = opts.idle
	if opts.budget == 0 {
		cfg.Options.Budget = flow.NewMeter()
	}
	if err := cfg.Options.Validate(); err != nil {
		return cfg, err
	}
	cfg.Identity, err = identity.LoadRoot(root, ".", deviceFile, true)
	if err != nil {
		return cfg, fmt.Errorf("load gateway pairing (approve the device before starting): %w", err)
	}
	return cfg, nil
}

func (opts gatewayOptions) serve(parent context.Context, cfg relay.Config, out io.Writer) error {
	ctx, stop := context.WithCancelCause(parent)
	defer stop(nil)
	var mu sync.Mutex
	log := func(fields map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(out).Encode(fields)
	}
	budget := cfg.Options.Budget
	cfg.Result = func(stats flow.Stats, err error) {
		if errors.Is(err, flow.ErrQuota) || budget.Exhausted() {
			stop(flow.ErrQuota)
		}
		log(map[string]any{"event": "flow", "ok": err == nil, "idle": errors.Is(err, flow.ErrIdle),
			"reserved_bytes": budget.Used(), "sent": stats.Sent, "received": stats.Received})
	}
	node, err := relay.Listen(cfg)
	if err != nil {
		return err
	}
	log(map[string]any{"event": "ready", "listen": node.Addr().String(), "transport": cfg.Transport,
		"public": cfg.Dynamic, "dual_stack": cfg.DualStack, "budget": opts.budget, "kbps": opts.kbps, "idle_seconds": cfg.Options.IdleTimeout.Seconds(), "sessions": cfg.MaxSessions})
	err = node.Serve(ctx)
	if errors.Is(context.Cause(ctx), flow.ErrQuota) {
		log(map[string]any{"event": "budget_exhausted", "budget": opts.budget, "reserved_bytes": budget.Used()})
		return flow.ErrQuota
	}
	log(map[string]any{"event": "stopped", "reserved_bytes": budget.Used()})
	return err
}
