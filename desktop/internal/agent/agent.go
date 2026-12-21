package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/app"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/session"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/update"
)

type Host struct {
	Show       func() error
	Quit       func()
	CancelBoot func()
	Approve    func(context.Context, string) bool
}

// Agent owns one set of application services, regardless of how many clients
// are connected. Construction must follow successful single-instance election.
type Agent struct {
	router         *Router
	host           Host
	Settings       *config.Store
	Adapters       *services.AdapterService
	Engine         *services.EngineService
	Logs           *services.SupportLogStore
	diagnostics    *services.DiagnosticsService
	mtu            *services.MTUService
	state          *observe.Store
	schedulingMu   sync.Mutex
	operations     *session.Manager
	exitMu         sync.Mutex
	updater        *update.Service
	ruleSets       *app.RuleSets
	requests       admission
	draining       atomic.Bool
	closing        atomic.Bool
	quitSignal     chan struct{}
	cancel         context.CancelFunc
	workers        sync.WaitGroup
	approvalMu     sync.Mutex
	cancelApproval context.CancelFunc
	linkIDs        sync.Map
}

func New(host Host) (*Agent, error) {
	settings := config.New()
	if err := settings.StartupError(); err != nil {
		return nil, fmt.Errorf("无法安全加载配置 %s，已保留原文件：%w", settings.StartupErrorPath(), err)
	}
	adapters := services.NewAdapterService(settings)
	if err := adapters.PinIdentities(); err != nil {
		return nil, fmt.Errorf("迁移网卡标识失败：%w", err)
	}
	logs := services.NewSupportLogStore()
	blocked := services.NewBlockedDomainService(settings)
	engine := services.NewEngineServiceWithDomains(settings, adapters, blocked, logs)
	d := services.NewDiagnosticsService(settings, adapters, logs, engine)
	mtu := services.NewMTUService(engine, settings)
	initial, err := engine.Snapshot()
	if err != nil {
		initial = services.EngineSnapshot{Phase: "failed", Stale: true, Reason: err.Error()}
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &Agent{
		router: NewRouter(), host: host, Settings: settings, Adapters: adapters, Engine: engine, Logs: logs,
		diagnostics: d, mtu: mtu, state: observe.New(initial), cancel: cancel, quitSignal: make(chan struct{}),
	}
	a.operations = session.New(a.state.Refresh)
	a.updater = update.New(settings.UpdateChannel, a.handoff)
	a.ruleSets = app.NewRuleSets(settings, adapters, engine.RulePublisher())
	a.registerControl()
	a.registerDesktop(desktopServices{
		diagnostics: d, mtu: mtu, blocked: blocked,
		routing:  app.NewRouting(settings, adapters, engine.RulePublisher()),
		ruleSets: a.ruleSets,
	})
	a.workers.Go(func() {
		a.state.Run(ctx, func() (services.EngineSnapshot, error) { return engine.SampleForAgent(ctx) })
	})
	a.workers.Go(func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				engine.CheckConnectivity(ctx)
			}
		}
	})
	return a, nil
}

func (a *Agent) Handle(ctx context.Context, p control.Peer, r control.Request) control.Response {
	if a.closing.Load() {
		return control.Response{ID: r.ID, AgentID: a.router.id, Version: control.Version, Error: control.Failure("closing", "后台正在退出")}
	}
	finish, accepted := a.admit(r.Method)
	if !accepted {
		return control.Response{ID: r.ID, AgentID: a.router.id, Version: control.Version, Error: control.Failure("busy", "正在清理网络，请稍候")}
	}
	if finish != nil {
		defer finish()
	}
	if !external(p.Role) {
		return a.router.Handle(ctx, p, r)
	}
	disabled, revision := a.Settings.AutomationState()
	forbidden := func() control.Response {
		return control.Response{ID: r.ID, AgentID: a.router.id, Version: control.Version, Error: control.Failure("forbidden", "后台已停用外部控制")}
	}
	if disabled {
		return forbidden()
	}
	out := a.router.Handle(ctx, p, r)
	if off, now := a.Settings.AutomationState(); off || now != revision {
		return forbidden()
	}
	if out.Error != nil && out.Error.Code == "execution" {
		out.Error = control.Failure("execution", "请求失败，请在 HypoMux 中查看详情")
	}
	return out
}

// The coordinator owns the transition from acceptance until cleanup
// completes. Engine.Snapshot can still describe the previous runtime while
// an operation waits for the lifecycle gate, including a superseding Stop.
func (a *Agent) project(view observe.View) observe.View {
	if a.draining.Load() {
		view.Snapshot.Phase = "stopping"
		return view
	}
	op := a.operations.Current()
	if op.State == "running" {
		switch op.Method {
		case "network.start":
			view.Snapshot.Phase = "starting"
		case "network.stop":
			view.Snapshot.Phase = "stopping"
		}
	}
	return view
}

func (a *Agent) State() observe.View { return a.project(a.state.Read()) }

// Read the latest commit after acquiring the publication lock so callers
// finishing out of order cannot publish an older set of preferences.
func (a *Agent) publishScheduling() {
	a.schedulingMu.Lock()
	defer a.schedulingMu.Unlock()
	a.state.UpdateScheduling(a.Settings.Scheduling())
}

func (a *Agent) registerControl() {
	on := a.router.register
	operators := []control.Role{control.Desktop, control.Launcher, control.CLI}
	on("agent.show", zero(func() (any, error) { return nil, a.host.Show() }), control.Launcher)
	on("agent.wait", func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
		if err := params(r); err != nil {
			return nil, err
		}
		select {
		case <-a.quitSignal:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(12 * time.Second):
			return false, nil
		}
	})
	on("agent.ping", get(func() bool { return true }), control.Launcher, control.Desktop)
	on("agent.quit", get(func() bool { a.host.Quit(); return true }), control.Launcher, control.Desktop)
	on("state.get", get(func() services.EngineSnapshot { return a.State().Snapshot }))
	on("state.view", get(a.State))
	on("state.wait", func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
		var since uint64
		if err := params(r, &since); err != nil {
			return nil, err
		}
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return a.project(a.state.Wait(wait, since)), nil
	})
	on("network.start", a.network, operators...)
	on("network.stop", a.network, operators...)
	on("operation.get", func(ctx context.Context, p control.Peer, r control.Request) (any, error) {
		var id string
		var wait bool
		if err := params(r, &id, &wait); err != nil {
			return nil, err
		}
		op, err := a.operations.Get(ctx, p.Role, id, wait)
		return projectOperation(p.Role, op), err
	}, operators...)
	on("operation.current", get(a.operations.Current))
	a.registerAutomation()
}

func (a *Agent) network(ctx context.Context, p control.Peer, r control.Request) (any, error) {
	if r.AgentID != a.router.id {
		return nil, control.Failure("stale", "请先核对后台身份再执行命令")
	}
	if prior, ok, err := a.operations.Lookup(p.Role, r); ok {
		return projectOperation(p.Role, prior), err
	}
	settings, revision := a.Settings.Read()
	mode := settings.Mode
	start := r.Method == "network.start"
	if start && p.Role == control.Desktop {
		if err := params(r, &mode); err != nil {
			return nil, err
		}
		if mode != "proxy" && mode != "tun" {
			return nil, control.Failure("invalid", "不支持的聚合模式")
		}
	} else if err := params(r); err != nil {
		return nil, err
	}
	submit := func() (control.Operation, error) {
		if a.host.CancelBoot != nil {
			a.host.CancelBoot()
		}
		var expected *config.Revisions
		if external(p.Role) {
			expected = &revision
		}
		return a.submit(p.Role, r, mode, expected)
	}
	if !external(p.Role) {
		return a.localCommand(ctx, submit)
	}
	message := "停止聚合，断开当前连接并还原网络设置"
	if start {
		message = fmt.Sprintf("按已保存设置启动 %s 聚合，使用 %d 张网卡", mode, len(settings.SelectedAdapterIDs))
	}
	op, err := a.withApproval(ctx, p, message, revision, mode, submit)
	return projectOperation(p.Role, op), err
}

func (a *Agent) submit(role control.Role, r control.Request, mode string, expected *config.Revisions) (session.Operation, error) {
	return a.operations.Submit(role, r, func(ctx context.Context) (any, error) {
		var snap services.EngineSnapshot
		var err error
		if r.Method == "network.start" {
			snap, err = a.Engine.StartChecked(ctx, mode, expected)
		} else {
			if expected != nil {
				if disabled, version := a.Settings.AutomationState(); disabled || version != expected.Automation {
					return nil, control.Failure("denied", "外部控制已停用")
				}
			}
			snap, err = a.Engine.Stop()
		}
		if err == nil || snap.CleanupPending {
			a.state.Publish(snap)
		}
		if err != nil {
			return nil, err
		}
		if external(role) {
			return publicStatus(snap), nil
		}
		return snap, nil
	})
}

// Command is for the native tray and login startup only. They take the same
// execution path and retain operation IDs, without relying on a WebView.
func (a *Agent) Command(ctx context.Context, start bool, mode string) (services.EngineSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return services.EngineSnapshot{}, err
	}
	method := "network.stop"
	if start {
		method = "network.start"
	}
	req, _ := control.NewRequest(method)
	op, err := a.localCommand(ctx, func() (control.Operation, error) {
		return a.submit(control.Launcher, req, mode, nil)
	})
	if err != nil {
		return services.EngineSnapshot{}, err
	}
	result, err := a.operations.Get(ctx, control.Launcher, op.ID, true)
	if err != nil {
		return services.EngineSnapshot{}, err
	}
	if result.Error != nil {
		return services.EngineSnapshot{}, result.Error
	}
	return a.State().Snapshot, nil
}

func (a *Agent) Close() error {
	return a.shutdown(false, a.Engine.Close)
}

// TryClose is used for a user-requested exit. Keep the native tray, UI and
// control pipe available if restoring the network fails.
func (a *Agent) TryClose() error {
	return a.shutdown(true, a.Engine.TryClose)
}

func (a *Agent) shutdown(allowRetry bool, closeEngine func() error) error {
	a.exitMu.Lock()
	defer a.exitMu.Unlock()
	if a.closing.Load() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	closeErr := a.drain(ctx)
	if closeErr == nil || !allowRetry {
		closeErr = errors.Join(closeErr, closeEngine())
	}
	if closeErr != nil && allowRetry {
		a.resumeAfterFailure()
		return closeErr
	}
	a.closing.Store(true)
	a.updater.Close()
	close(a.quitSignal)
	a.cancel()
	a.state.Refresh()
	a.workers.Wait()
	return closeErr
}
