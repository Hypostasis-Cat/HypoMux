package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

// The start attempt owns these workers until the TUN session commits.
// Worker exit does not revoke any other exit or change sing-box routing.
type tunRoutes struct {
	proxies  *liveProxies
	cancel   context.CancelFunc
	workers  sync.WaitGroup
	failed   chan struct{}
	once     sync.Once
	monitors []routeMonitor
}

type routeMonitor struct {
	exit   string
	worker context.Context
	live   *engineclient.RouteMonitor
}

var errTUNRemote = errors.New("多路径出口不可用，请检查配对文件和本机监听后重新启动 TUN")

func (r *tunRoutes) check() error {
	if r != nil {
		select {
		case <-r.failed:
			return errTUNRemote
		default:
		}
	}
	return nil
}

func (r *tunRoutes) close() {
	if r != nil {
		r.cancel()
		r.workers.Wait()
	}
}

// Keep the Agent's loopback listeners bound until the active session ends.
// A failed route stops forwarding immediately, independently of its peers.
func (r *tunRoutes) observe(snapshot *EngineSnapshot, status engineStatusResult, sample bool) {
	if r == nil {
		return
	}
	ended := status.Engine.State == "failed" || status.Engine.State == "stopped" ||
		status.Tun == nil || status.Tun.State == "failed" || status.Tun.State == "stopped"
	if sample && ended {
		r.cancel()
	}
	snapshot.GatewayPaths = nil
	if !ended && !status.CleanupPending && (snapshot.Phase == "running" || snapshot.Phase == "degraded") {
		for _, m := range r.monitors {
			snapshot.GatewayPaths = append(snapshot.GatewayPaths, m.live.Paths(m.exit, m.worker.Err() != nil)...)
		}
	}
	if !status.CleanupPending && (snapshot.Phase == "running" || snapshot.Phase == "degraded") && (ended || r.check() != nil) {
		snapshot.Phase = "degraded"
		snapshot.Reason = strings.TrimSpace(errTUNRemote.Error() + " " + snapshot.Reason)
	}
}

type runRoute func(context.Context, engineclient.MultipathRequest, func(*engineclient.MultipathProxy)) engineclient.MultipathReply
type routeOwner func(*net.TCPConn, uint32) bool

func startTUNRoutes(parent context.Context, path string, plan networkPlan, run runRoute) (*tunRoutes, map[string]engineclient.MultipathProxy, error) {
	return startVerifiedRoutes(parent, path, plan, run, ownsRouteConnection)
}

func startVerifiedRoutes(parent context.Context, path string, plan networkPlan, run runRoute, owns routeOwner) (*tunRoutes, map[string]engineclient.MultipathProxy, error) {
	targets, digest := plan.remote, plan.remoteDigest
	if len(targets) == 0 {
		return nil, nil, nil
	}
	// Use the exact plan reviewed by the Agent. Never replace its digest
	// with a fresh read between starting individual exit workers.
	base := engineclient.MultipathRequest{Mode: "route", Scheduler: "adaptive", PlanPath: path, PlanSHA256: digest}
	if !base.ValidPlanDigest() {
		return nil, nil, errTUNRemote
	}
	start, finish := context.WithTimeout(parent, 10*time.Second)
	defer finish()
	// The launch deadline cannot own a committed session. The open stdin
	// pipe is its lease, including if the desktop process unexpectedly exits.
	ctx, cancel := context.WithCancel(context.Background())
	r := &tunRoutes{cancel: cancel, failed: make(chan struct{})}
	proxies := make(map[string]engineclient.MultipathProxy, len(targets))
	for _, id := range slices.Sorted(maps.Keys(targets)) {
		if err := start.Err(); err != nil {
			r.close()
			return nil, nil, err
		}
		req := base
		req.ExitID, req.Target = id, targets[id]
		req.ApprovedSlots = plan.approvedSlots[id]
		if !req.ValidPlanDigest() {
			r.close()
			return nil, nil, errTUNRemote
		}
		ready := make(chan engineclient.MultipathProxy, 1)
		worker, retired := context.WithCancel(ctx)
		req.Live = new(engineclient.RouteMonitor)
		r.monitors = append(r.monitors, routeMonitor{exit: id, worker: worker, live: req.Live})
		r.workers.Go(func() {
			run(ctx, req, func(p *engineclient.MultipathProxy) { ready <- *p })
			retired()
			if ctx.Err() == nil {
				r.once.Do(func() { close(r.failed) })
			}
		})
		select {
		case <-start.Done():
			r.close()
			return nil, nil, start.Err()
		case <-r.failed:
			r.close()
			return nil, nil, errTUNRemote
		case p := <-ready:
			guarded, err := r.guardListener(ctx, worker, p, owns)
			if err != nil || !checkRouteListener(start, guarded) || r.check() != nil {
				r.close()
				if start.Err() != nil {
					return nil, nil, start.Err()
				}
				return nil, nil, errTUNRemote
			}
			proxies[id] = guarded
		}
	}
	return r, proxies, nil
}

// sing-box authenticates to a SOCKS server, but SOCKS does not authenticate
// that server to sing-box. Publish only a session-owned listener. Even when
// a worker crashes, its old address cannot receive credentials or traffic.
func (r *tunRoutes) guardListener(session, worker context.Context, p engineclient.MultipathProxy, owns routeOwner) (engineclient.MultipathProxy, error) {
	if !p.Valid() || p.WorkerPID == 0 || owns == nil {
		return engineclient.MultipathProxy{}, errTUNRemote
	}
	cfg := routeListenConfig()
	ln, err := cfg.Listen(session, "tcp4", "127.0.0.1:0")
	if err != nil {
		return engineclient.MultipathProxy{}, err
	}
	r.workers.Go(func() {
		stop := context.AfterFunc(session, func() { _ = ln.Close() })
		defer stop()
		defer ln.Close()
		// Reserve one control stream per SOCKS CONNECT or UDP association.
		// The per-exit worker and the node enforce their own flow limits.
		slots := make(chan struct{}, 512)
		for {
			conn, err := ln.Accept()
			if err != nil {
				if session.Err() == nil {
					r.once.Do(func() { close(r.failed) })
				}
				return
			}
			if worker.Err() != nil {
				_ = conn.Close()
				continue
			}
			select {
			case slots <- struct{}{}:
				r.workers.Go(func() {
					defer func() { <-slots }()
					relayRoute(worker, conn.(*net.TCPConn), p, owns)
				})
			default:
				_ = conn.Close()
			}
		}
	})
	return engineclient.MultipathProxy{Address: ln.Addr().String(), User: p.User, Password: p.Password}, nil
}

func relayRoute(ctx context.Context, client *net.TCPConn, p engineclient.MultipathProxy, owns routeOwner) {
	defer client.Close()
	c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp4", p.Address)
	if err != nil {
		return
	}
	server := c.(*net.TCPConn)
	defer server.Close()
	// Check the connected tuple, not a listener snapshot taken before dial.
	if !owns(server, p.WorkerPID) || ctx.Err() != nil {
		return
	}
	closeBoth := func() { _ = client.Close(); _ = server.Close() }
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	copyHalf := func(dst, src *net.TCPConn) int64 {
		n, err := io.Copy(dst, src)
		if err != nil {
			closeBoth()
		} else {
			_ = dst.CloseWrite()
		}
		return n
	}
	var copies sync.WaitGroup
	copies.Go(func() { copyHalf(server, client) })
	// Method, authentication and IPv4 CONNECT replies require at least
	// 2 + 2 + 10 bytes. Drop stalled clients on early authentication EOF.
	// An established stream may keep uploading after receiving a FIN.
	if copyHalf(client, server) < 14 {
		_ = client.CloseRead()
	}
	copies.Wait()
}

// Complete SOCKS5 method negotiation and password authentication locally.
// Close before CONNECT, without opening a remote path or sending user data.
func checkRouteListener(parent context.Context, p engineclient.MultipathProxy) bool {
	if !p.Valid() {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", p.Address)
	if err != nil {
		return false
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	exchange := func(b []byte, want [2]byte) bool {
		if _, err := c.Write(b); err != nil {
			return false
		}
		var got [2]byte
		_, err := io.ReadFull(c, got[:])
		return err == nil && got == want
	}
	if !exchange([]byte{5, 1, 2}, [2]byte{5, 2}) {
		return false
	}
	auth := append([]byte{1, byte(len(p.User))}, p.User...)
	auth = append(auth, byte(len(p.Password)))
	auth = append(auth, p.Password...)
	defer clear(auth)
	return exchange(auth, [2]byte{1, 0}) && ctx.Err() == nil
}

// Once tun.activate returns, Core has either staged/loaded the configuration
// or rejected it. Retire only the exact files produced by this attempt.
type routeConfig struct{ path, digest string }

func (c routeConfig) remove() error {
	if name := filepath.Base(c.path); name != "sing-box.json" && name != "sing-box-ipv4.json" {
		return errors.New("多路径运行配置名称无效")
	}
	before, err := os.Lstat(c.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !before.Mode().IsRegular() {
		return errors.New("无法核对多路径运行配置")
	}
	f, err := os.Open(c.path)
	if err != nil {
		return err
	}
	hash := sha256.New()
	info, err := f.Stat()
	if err == nil && os.SameFile(before, info) {
		_, err = io.Copy(hash, io.LimitReader(f, before.Size()+1))
	}
	_ = f.Close()
	after, statErr := os.Lstat(c.path)
	if err != nil || statErr != nil || !os.SameFile(before, after) || hex.EncodeToString(hash.Sum(nil)) != c.digest {
		return errors.New("多路径运行配置已被替换，保留当前文件")
	}
	return os.Remove(c.path)
}
