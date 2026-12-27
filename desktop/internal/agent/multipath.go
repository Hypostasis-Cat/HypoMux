package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
)

type multipathStatus struct {
	engineclient.MultipathRequest
	engineclient.MultipathReply
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func idleMultipath(plan string) multipathStatus {
	var s multipathStatus
	s.State, s.PlanPath = "idle", plan
	return s
}

// One private task, separate from network operations, logs, history and the
// status projection read by automation. Never cache a credential-bearing reply.
type multipathTool struct {
	mu     sync.Mutex
	status multipathStatus
	cancel context.CancelFunc
	done   chan struct{}
	recent [64]string
	next   int
	run    func(context.Context, engineclient.MultipathRequest, func(*engineclient.MultipathProxy)) engineclient.MultipathReply
}

var multipathExit = regexp.MustCompile(`^remote_[a-z0-9_]{1,41}$`)

func parseMultipath(raw json.RawMessage) (engineclient.MultipathRequest, bool) {
	var req engineclient.MultipathRequest
	if len(raw) > 1024 {
		return req, false
	}
	fields, err := jsonobject.Fields(raw)
	if err != nil {
		return req, false
	}
	for key, value := range fields {
		if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return req, false
		}
		switch key {
		case "mode", "scheduler", "exit_id", "target":
		default:
			return req, false
		}
	}
	if json.Unmarshal(raw, &req) != nil ||
		(req.Scheduler != "adaptive" && req.Scheduler != "eta" && req.Scheduler != "balanced") {
		return req, false
	}
	switch req.Mode {
	case "independent", "shared":
		return req, len(fields) == 2
	case "paired":
		return req, len(fields) == 3 && multipathExit.MatchString(req.ExitID)
	case "proxy":
		target, err := netip.ParseAddrPort(req.Target)
		ip, port := target.Addr(), target.Port()
		// Core enforces the full special-address and node policy before use.
		return req, len(fields) == 4 && multipathExit.MatchString(req.ExitID) && err == nil &&
			ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && (port == 80 || port == 443 || port >= 1024)
	}
	return req, false
}

func (a *Agent) registerMultipath() {
	m := &a.multipath
	m.run = engineclient.RunMultipath
	m.status.State = "idle"
	plan := filepath.Join(filepath.Dir(a.Settings.ConfigPath()), "multipath", "plan.json")
	handle := func(ctx context.Context, p control.Peer, r control.Request) (any, error) {
		if p.PID == 0 {
			return nil, control.Failure("forbidden", "未识别桌面进程")
		}
		if r.AgentID != a.router.id {
			return nil, control.Failure("stale", "请先核对后台身份")
		}
		if r.Method == "multipath.start" {
			var raw json.RawMessage
			if err := params(r, &raw); err != nil {
				return nil, err
			}
			req, ok := parseMultipath(raw)
			if !ok {
				return engineclient.MultipathReply{State: "error", Error: "invalid_request"}, nil
			}
			if req.ExitID != "" {
				req.PlanPath = plan
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if a.draining.Load() || m.done != nil {
				return engineclient.MultipathReply{State: "error", Error: "busy"}, nil
			}
			if slices.Contains(m.recent[:], r.ID) {
				return nil, control.Failure("stale", "请查询原测试状态")
			}
			m.recent[m.next] = r.ID
			m.next = (m.next + 1) % len(m.recent)
			lifetime := 45 * time.Second
			if req.Mode == "proxy" {
				lifetime = 10 * time.Minute
			}
			task, cancel := context.WithTimeout(context.Background(), lifetime)
			m.cancel, m.done = cancel, make(chan struct{})
			m.status = multipathStatus{MultipathRequest: req, MultipathReply: engineclient.MultipathReply{State: "running"}}
			a.workers.Go(func() { m.execute(task, req) })
			return m.snapshot(plan), nil
		}
		if err := params(r); err != nil {
			return nil, err
		}
		if r.Method == "multipath.stop" {
			if done := m.stop(); done != nil {
				select {
				case <-done:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			// A new start may already have won the lock after our task
			// exited. Its result and credentials belong to that task alone.
			return idleMultipath(plan), nil
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.snapshot(plan), nil
	}
	a.router.register("multipath.start", handle, control.Desktop)
	a.router.register("multipath.status", handle, control.Desktop)
	a.router.register("multipath.stop", boundedWait(2, handle), control.Desktop)
}

// Called with mu held. The path is for display, even when the demo never
// opens a plan. Credentials are immutable once published and never archived.
func (m *multipathTool) snapshot(plan string) multipathStatus {
	s := m.status
	s.PlanPath = plan
	if s.ExpiresAt != nil && !time.Now().Before(*s.ExpiresAt) {
		return idleMultipath(plan)
	}
	return s
}

func (m *multipathTool) execute(ctx context.Context, req engineclient.MultipathRequest) {
	reply := m.run(ctx, req, func(proxy *engineclient.MultipathProxy) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if ctx.Err() == nil {
			deadline, _ := ctx.Deadline()
			expiry := deadline.UTC()
			m.status.State, m.status.Proxy, m.status.ExpiresAt = "listening", proxy, &expiry
		}
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	err := ctx.Err()
	if err == context.Canceled || reply.State == "idle" || (err == context.DeadlineExceeded && m.status.Proxy != nil) {
		m.status = idleMultipath("")
	} else {
		if err == context.DeadlineExceeded {
			reply = engineclient.MultipathReply{State: "error", Error: "timeout"}
		}
		m.status = multipathStatus{MultipathRequest: req, MultipathReply: reply}
	}
	m.cancel()
	close(m.done)
	m.done, m.cancel = nil, nil
}

func (m *multipathTool) stop() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
	}
	m.status = idleMultipath("")
	return m.done
}
