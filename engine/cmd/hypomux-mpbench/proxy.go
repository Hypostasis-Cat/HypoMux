package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Receive one short line through a private pipe from the launcher. The
// secret never appears in the process command line or the readiness event.
func readCredentials(input io.Reader) (remoteclient.Credentials, error) {
	line, err := bufio.NewReaderSize(input, 514).ReadString('\n')
	invalid := errors.New("expected one username:password line on stdin (password >= 16 bytes)")
	if err != nil || len(line) > 513 {
		return remoteclient.Credentials{}, invalid
	}
	user, password, ok := strings.Cut(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), ":")
	if !ok || len(user) < 1 || len(user) > 255 || len(password) < 16 || len(password) > 255 || strings.ContainsAny(user+password, "\x00\r\n") {
		return remoteclient.Credentials{}, invalid
	}
	return remoteclient.Credentials{User: user, Password: password}, nil
}

func proxy(parent context.Context, args []string, input io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("mpbench proxy", flag.ContinueOnError)
	plan := fs.String("plan", "", "paired lab profile")
	id := fs.String("exit", "", "one remote exit ID from -plan")
	port := fs.Int("port", 0, "local TCP port on 127.0.0.1 (0 = automatic)")
	dest := fs.String("target", "", "approved IPv4:port or bench for the synthetic service")
	life := fs.Duration("lifetime", 5*time.Minute, "hard stop after this interval, 1s..1h")
	algorithm := fs.String("scheduler", "balanced", "sender scheduler: balanced, eta or adaptive")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *port < 0 || (*port != 0 && *port < 1024) || *port > 65535 || *life < time.Second || *life > time.Hour || *plan == "" || *id == "" {
		return errors.New("expected a profile, an exit, an unprivileged port and a limited lifetime")
	}
	target := mpbench.Service
	if *dest != "bench" {
		var err error
		target, err = netip.ParseAddrPort(*dest)
		if err != nil {
			return policy.ErrTarget
		}
	}
	exit, err := remoteclient.LoadExit(*plan, *id, target)
	if err != nil {
		return err
	}
	if *dest != "bench" {
		if err = policy.PublicTarget(exit.Node.Addr(), exit.Service); err != nil {
			return err
		}
	}
	exit.Options.Selection = flow.Selection(*algorithm)
	if err = exit.Validate(); err != nil {
		return err
	}
	if file, ok := input.(*os.File); ok {
		info, e := file.Stat()
		if e != nil || info.Mode()&os.ModeCharDevice != 0 {
			return errors.New("send the local SOCKS credentials over a private pipe, not an interactive terminal")
		}
	}
	auth, err := readCredentials(io.LimitReader(input, 514))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, *life)
	defer cancel()
	return serveLocal(ctx, exit, auth, *port, out)
}

func serveLocal(parent context.Context, exit remoteclient.Exit, auth remoteclient.Credentials, port int, out io.Writer) error {
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return err
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	enc := json.NewEncoder(out)
	if err = enc.Encode(map[string]any{"event": "ready", "tcp_port": l.Addr().(*net.TCPAddr).Port}); err != nil {
		return err
	}
	limit := make(chan struct{}, 2)
	var completed, failed atomic.Uint64
	for {
		c, err := l.AcceptTCP()
		if err != nil {
			if ctx.Err() == nil {
				return err
			}
			wg.Wait()
			return enc.Encode(map[string]any{"event": "stopped", "completed": completed.Load(), "failed": failed.Load()})
		}
		select {
		case limit <- struct{}{}:
			wg.Go(func() {
				defer func() { <-limit }()
				if _, err := exit.ServeSOCKS(ctx, c, auth); err != nil {
					failed.Add(1)
				} else {
					completed.Add(1)
				}
			})
		default:
			failed.Add(1)
			c.Close()
		}
	}
}
