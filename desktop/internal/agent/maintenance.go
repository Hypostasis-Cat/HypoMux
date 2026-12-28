package agent

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/update"
)

// Admission closes atomically with counting already admitted calls. Waiting
// for those calls never holds a lock needed by a request or its compensation.
type admission struct {
	mu     sync.Mutex
	active int
	idle   chan struct{}
}

func (a *Agent) admit(method string) (finish func(), ok bool) {
	switch method {
	case "hello", "agent.wait", "agent.ping", "state.get", "state.view", "state.wait", "status", "status.wait", "traffic", "traffic.wait", "operation.get", "operation.current", "update.progress":
		return nil, true
	case "update.install", "update.check", "update.download", "update.redownload":
		// The updater owns its tasks. Installation serializes with exit via
		// exitMu and must never wait for its own control request.
		return nil, !a.draining.Load()
	}
	g := &a.requests
	g.mu.Lock()
	defer g.mu.Unlock()
	if a.draining.Load() {
		return nil, false
	}
	g.active++
	return g.release, true
}

func (g *admission) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.active--
	if g.active == 0 && g.idle != nil {
		close(g.idle)
		g.idle = nil
	}
}

// Called with exitMu held. A failed interactive exit and a failed installation
// both leave the normal retry path available, without restarting old sessions.
func (a *Agent) drain(ctx context.Context) error {
	g := &a.requests
	g.mu.Lock()
	a.draining.Store(true)
	if g.active > 0 && g.idle == nil {
		g.idle = make(chan struct{})
	}
	idle := g.idle
	g.mu.Unlock()
	a.state.Refresh()
	if a.host.CancelBoot != nil {
		a.host.CancelBoot()
	}
	a.revokeApproval()
	transferDone := a.diagnostics.Shutdown()
	multipathDone := a.multipath.stop()
	a.mtu.Cancel()
	a.ruleSets.Pause()
	if err := a.operations.Close(ctx); err != nil {
		return err
	}
	for _, done := range []<-chan struct{}{idle, transferDone, multipathDone} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (a *Agent) resumeAfterFailure() {
	a.diagnostics.ResumeAfterFailedExit()
	a.ruleSets.Resume()
	a.operations.ResumeAfterFailedExit()
	a.draining.Store(false)
	a.state.Refresh()
}

func (a *Agent) install(ctx context.Context, id string, uiPID uint32) error {
	if a.host.Quit == nil {
		return errors.New("应用退出清理尚未初始化")
	}
	if !a.exitMu.TryLock() {
		return update.ErrBusy
	}
	defer a.exitMu.Unlock()
	if a.closing.Load() || a.draining.Load() {
		return update.ErrBusy
	}
	return a.updater.Install(ctx, id, uiPID)
}

func (a *Agent) handoff(ctx context.Context, launch func() error) error {
	return a.maintain(ctx, a.Engine.Stop, launch)
}

func (a *Agent) maintain(parent context.Context, stop func() (services.EngineSnapshot, error), launch func() error) (err error) {
	ctx, cancel := context.WithTimeout(parent, 100*time.Second)
	defer cancel()
	defer func() {
		if err != nil {
			a.resumeAfterFailure()
		}
	}()
	if err = a.drain(ctx); err != nil {
		return err
	}
	snapshot, err := stop()
	if err == nil || snapshot.CleanupPending {
		a.state.Publish(snapshot)
	}
	if err != nil {
		return err
	}
	if snapshot.CleanupPending || snapshot.Stale || snapshot.Phase != "stopped" {
		return errors.New("网络资源尚未确认释放，已取消安装")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return launch()
}

func (a *Agent) registerUpdates() {
	u := a.updater
	a.router.register("update.progress", get(u.Progress))
	waiters := make(waitBudget, 4)
	a.router.register("update.check", waiters.wrap(func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
		if err := params(r); err != nil {
			return nil, err
		}
		return u.CheckContext(ctx)
	}))
	transfer := func(start func(context.Context, update.ReleaseInfo) (string, error)) call {
		return func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
			var release update.ReleaseInfo
			if err := params(r, &release); err != nil {
				return nil, err
			}
			return start(ctx, release)
		}
	}
	a.router.register("update.download", waiters.wrap(transfer(u.Download)))
	a.router.register("update.redownload", waiters.wrap(transfer(u.Redownload)))
	a.router.register("update.install", func(ctx context.Context, p control.Peer, r control.Request) (any, error) {
		var id string
		if err := params(r, &id); err != nil {
			return nil, err
		}
		if err := a.install(ctx, id, p.PID); err != nil {
			return nil, err
		}
		a.host.Quit()
		return nil, nil
	})
}
