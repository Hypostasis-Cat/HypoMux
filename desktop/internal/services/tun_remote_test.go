package services

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

const fixtureRouteDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// The synthetic worker only accepts the local readiness exchange. It
// never accepts a target address or opens any outbound connections.
type tunRouteProcessFixture struct {
	plan       string
	targets    map[string]string
	crash      chan struct{}
	reject     string
	live, seen atomic.Int32
}

func (f *tunRouteProcessFixture) runner(t *testing.T) runRoute {
	return func(ctx context.Context, q engineclient.MultipathRequest, notify func(*engineclient.MultipathProxy)) engineclient.MultipathReply {
		failed := engineclient.MultipathReply{State: "error", Error: "failed"}
		if q.Mode != "route" || q.Target != f.targets[q.ExitID] || q.PlanPath != f.plan || q.Scheduler != "adaptive" || q.PlanSHA256 != fixtureRouteDigest {
			t.Error("route does not match the plan")
			return failed
		}
		f.live.Add(1)
		defer f.live.Add(-1)
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Error(err)
			return failed
		}
		defer ln.Close()
		stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
		defer stop()
		p := engineclient.MultipathProxy{Address: ln.Addr().String(), User: "demo", Password: "secret-test-pass", WorkerPID: uint32(os.Getpid())}
		notify(&p)
		c, err := ln.Accept()
		if err != nil {
			return failed
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		read := func(want []byte) bool {
			got := make([]byte, len(want))
			_, err := io.ReadFull(c, got)
			return err == nil && bytes.Equal(got, want)
		}
		if !read([]byte{5, 1, 2}) {
			t.Error("missing authentication negotiation")
			return failed
		}
		_, _ = c.Write([]byte{5, 2})
		if !read([]byte("\x01\x04demo\x10secret-test-pass")) {
			t.Error("invalid password exchange")
			return failed
		}
		if q.ExitID == f.reject {
			_, _ = c.Write([]byte{1, 1})
			return failed
		}
		f.seen.Add(1)
		_, _ = c.Write([]byte{1, 0})
		if n, _ := c.Read(make([]byte, 1)); n != 0 {
			t.Error("readiness attempted CONNECT")
		}
		if q.ExitID == "remote_a" {
			select {
			case <-ctx.Done():
			case <-f.crash:
			}
		} else {
			<-ctx.Done()
		}
		return failed
	}
}

func fixtureOwner(c *net.TCPConn, pid uint32) bool {
	if runtime.GOOS == "windows" {
		return ownsRouteConnection(c, pid)
	}
	return pid == uint32(os.Getpid())
}

func TestTUNRoutesOwnershipAndIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := tunRouteProcessFixture{plan: "test", targets: map[string]string{"remote_a": "1.1.1.1:443", "remote_b": "9.9.9.9:8443"}, crash: make(chan struct{})}
	r, proxies, err := startVerifiedRoutes(ctx, f.plan, networkPlan{remoteDigest: fixtureRouteDigest, remote: f.targets}, f.runner(t), fixtureOwner)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	if len(proxies) != 2 || f.seen.Load() != 2 || proxies["remote_a"].Address == proxies["remote_b"].Address {
		t.Fatal("bad listener mapping")
	}
	s := &EngineService{settings: config.Open(t.TempDir(), config.Autostart{})}
	a := startAttempt{service: s, mode: "tun", routes: r}
	if _, err = a.publish(ctx); err != nil {
		t.Fatal(err)
	}
	a.end()
	cancel()
	if f.live.Load() != 2 || s.activeTUN.routes != r || a.routes != nil {
		t.Fatal("commit did not transfer worker ownership")
	}
	close(f.crash)
	select {
	case <-r.failed:
	case <-time.After(3 * time.Second):
		t.Fatal("missed unexpected worker exit")
	}
	snap := EngineSnapshot{Phase: "running"}
	status := engineStatusResult{Engine: engineState{State: "running"}, Tun: &tunStatus{State: "running"}}
	r.observe(&snap, status, true)
	if snap.Phase != "degraded" || snap.Reason == "" || f.live.Load() != 1 {
		t.Fatal("one failed route changed another listener or went unnoticed")
	}
	addr := proxies["remote_a"].Address
	if replacement, err := net.Listen("tcp4", addr); err == nil {
		replacement.Close()
		t.Fatal("a crashed worker freed the published TUN port")
	}
	if checkRouteListener(t.Context(), proxies["remote_a"]) {
		t.Fatal("authenticated a retired listener")
	}
	status.Tun = nil // stopped is omitted by Core
	r.observe(&snap, status, false)
	if f.live.Load() != 1 {
		t.Fatal("read-only snapshot interfered with running session")
	}
	r.observe(&snap, status, true)
	r.workers.Wait()
	s.clearTUNResourcesLocked().close()
	if f.live.Load() != 0 || s.activeTUN.routes != nil {
		t.Fatal("workers leaked after terminal TUN status")
	}
}

func TestTUNRoutesRollback(t *testing.T) {
	f := tunRouteProcessFixture{targets: map[string]string{"remote_a": "1.1.1.1:443", "remote_b": "9.9.9.9:8443"}, reject: "remote_b"}
	plan := networkPlan{remote: f.targets}
	if _, _, err := startVerifiedRoutes(t.Context(), f.plan, plan, f.runner(t), fixtureOwner); !errors.Is(err, errTUNRemote) || f.seen.Load() != 0 {
		t.Fatal("started a route without the reviewed plan digest")
	}
	plan.remoteDigest = fixtureRouteDigest
	r, p, err := startVerifiedRoutes(t.Context(), f.plan, plan, f.runner(t), fixtureOwner)
	if !errors.Is(err, errTUNRemote) || r != nil || p != nil || f.live.Load() != 0 || f.seen.Load() != 1 {
		t.Fatal("partial listener set accepted or leaked", err)
	}
	f.reject = ""
	r, _, err = startVerifiedRoutes(t.Context(), f.plan, plan, f.runner(t), fixtureOwner)
	if err != nil {
		t.Fatal(err)
	}
	a := startAttempt{service: &EngineService{}, mode: "tun", routes: r}
	a.end() // Failure after child startup but before commit.
	if f.live.Load() != 0 {
		t.Fatal("uncommitted attempt left a listener")
	}
}

func TestTUNRouteRejectsUnexpectedWorkerBeforeSOCKS(t *testing.T) {
	// A listening port by itself is not proof of identity. A different
	// process must not get even the first byte of a SOCKS greeting.
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_ = ln.SetDeadline(time.Now().Add(4 * time.Second))
	ctx, cancel := context.WithCancel(t.Context())
	r := &tunRoutes{cancel: cancel, failed: make(chan struct{})}
	defer r.close()
	fake := engineclient.MultipathProxy{Address: ln.Addr().String(), User: "fixture", Password: "fake-credential-fixture", WorkerPID: uint32(os.Getpid()) + 1}
	front, err := r.guardListener(ctx, ctx, fake, fixtureOwner)
	if err != nil {
		t.Fatal(err)
	}
	if checkRouteListener(ctx, front) {
		t.Fatal("accepted an unrelated process")
	}
	c, err := ln.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("wrong worker received traffic or was left connected (%d, %v)", n, err)
	}
}

func TestTUNRouteStartupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var exited bool
		stall := func(ctx context.Context, _ engineclient.MultipathRequest, _ func(*engineclient.MultipathProxy)) engineclient.MultipathReply {
			<-ctx.Done()
			exited = true
			return engineclient.MultipathReply{}
		}
		start := time.Now()
		_, _, err := startTUNRoutes(t.Context(), "", networkPlan{remoteDigest: fixtureRouteDigest, remote: map[string]string{"remote_a": "1.1.1.1:443"}}, stall)
		if !errors.Is(err, context.DeadlineExceeded) || !exited || time.Since(start) != 10*time.Second {
			t.Fatal("unbounded route startup", err)
		}
	})
}

func TestTUNRouteConfigOwnership(t *testing.T) {
	data := []byte(`{"username":"test-user","password":"test-password"}`)
	dir := t.TempDir()
	for _, name := range []string{"sing-box.json", "sing-box-ipv4.json"} {
		c := routeConfig{path: filepath.Join(dir, name), digest: fmt.Sprintf("%x", sha256.Sum256(data))}
		if err := os.WriteFile(c.path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := c.remove(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(c.path); !os.IsNotExist(err) {
			t.Fatal("private config retained")
		}
		if err := os.WriteFile(c.path, []byte("replacement"), 0600); err != nil {
			t.Fatal(err)
		}
		if c.remove() == nil {
			t.Fatal("replacement accepted")
		}
		if b, err := os.ReadFile(c.path); err != nil || string(b) != "replacement" {
			t.Fatal("unrelated content removed")
		}
	}
	for _, raw := range []string{string(data), fmt.Sprintf("%q", data)} {
		if clean := sanitizeLogText(raw); !json.Valid([]byte(clean)) || strings.Contains(clean, "test-user") || strings.Contains(clean, "test-password") {
			t.Fatal("credentials leaked into support log")
		}
	}
}
