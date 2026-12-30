package agent

import (
	"context"
	"encoding/json"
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
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/usersecret"
)

type Host struct {
	Privilege  services.HostPrivilegeCompatibility
	Show       func() error
	Quit       func()
	CancelBoot func()
	Approve    func(context.Context, string) bool
}

// Agent owns one set of application services, regardless of how many clients
// are connected. Construction must follow successful single-instance election.
type Agent struct {
	router            *Router
	host              Host
	Settings          *config.Store
	Adapters          *services.AdapterService
	Engine            *services.EngineService
	Logs              *services.SupportLogStore
	diagnostics       *services.DiagnosticsService
	cliPreflight      *services.TunService
	cancelProbe       context.CancelFunc
	cancelNATProbe    context.CancelFunc
	multipath         multipathTool
	mtu               *services.MTUService
	state             *observe.Store
	schedulingMu      sync.Mutex
	gatewayRulesMu    sync.Mutex // serialize deleting an exit with changes to its rule references
	operations        *session.Manager
	exitMu            sync.Mutex
	updater           *update.Service
	ruleSets          *app.RuleSets
	requests          admission
	draining          atomic.Bool
	closing           atomic.Bool
	quitSignal        chan struct{}
	cancel            context.CancelFunc
	workers           sync.WaitGroup
	approvalMu        sync.Mutex
	cancelApproval    context.CancelFunc
	linkIDs           sync.Map
	waitingNetwork    atomic.Bool
	repairRequests    chan struct{}
	approvalInventory func() ([]services.AdapterView, error)
}

func New(host Host) (*Agent, error) {
	settings := config.New()
	if err := settings.StartupError(); err != nil {
		return newRepairAgent(host, settings), nil
	}
	adapters := services.NewAdapterService(settings)
	if err := adapters.PinIdentities(); err != nil {
		return nil, fmt.Errorf("迁移网卡标识失败：%w", err)
	}
	logs := services.NewSupportLogStore()
	blocked := services.NewBlockedDomainService(settings)
	engine := services.NewEngineServiceWithDomainsAndHostPrivilege(settings, adapters, blocked, host.Privilege, logs)
	d := services.NewDiagnosticsService(settings, adapters, logs, engine)
	mtu := services.NewMTUService(engine, settings)
	initial, err := engine.Snapshot()
	if err != nil {
		prefs := settings.Observation()
		initial = services.EngineSnapshot{Phase: "failed", Stale: true, Reason: err.Error(),
			Mode: prefs.Mode, Strategy: prefs.Strategy, SampledAt: time.Now()}
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &Agent{
		router: NewRouter(), host: host, Settings: settings, Adapters: adapters, Engine: engine, Logs: logs,
		diagnostics: d, cliPreflight: services.NewTunService(settings, adapters),
		mtu: mtu, state: observe.New(initial), cancel: cancel, quitSignal: make(chan struct{}),
		approvalInventory: adapters.List,
	}
	a.operations = session.New(a.state.Refresh)
	a.router.cliRestrictions = func() config.CLIRestrictions { return settings.Observation().CLIRestrictions }
	a.updater = update.New(settings.UpdateChannel, a.handoff)
	a.ruleSets = app.NewRuleSets(settings, adapters, engine.RulePublisher())
	a.workers.Go(func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Join the normal admission barrier so shutdown waits for
				// any publication already in progress.
				if finish, ok := a.admit("rulesets.refresh"); ok {
					a.ruleSets.RefreshDue(ctx)
					finish()
				}
			}
		}
	})
	a.registerControl()
	a.registerDesktop(desktopServices{
		diagnostics: d, mtu: mtu, blocked: blocked,
		routing:  app.NewRouting(settings, adapters, engine.RulePublisher()).WithProxySealer(usersecret.Seal),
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
	// An ordinary second launch may wake an existing administrator session.
	// Do not let a lower-privilege client issue commands through that Agent.
	if a.host.Privilege.Elevated && !p.Elevated &&
		!(p.Role == control.Launcher && (r.Method == "agent.show" || r.Method == "agent.ping")) {
		return control.Response{ID: r.ID, AgentID: a.router.id, Version: control.Version,
			Error: control.Failure("forbidden", "后台正在以管理员权限运行，当前客户端只能通过主程序打开窗口")}
	}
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
	if disabled || a.RepairRequired() {
		return forbidden()
	}
	out := a.router.Handle(ctx, p, r)
	if off, now := a.Settings.AutomationState(); off || now != revision {
		reply := forbidden()
		// A revocation can race with a committed submit. Acknowledge only
		// its request ID, keeping the operation result private.
		switch r.Method {
		case "network.start", "network.stop", "scheduling.set", "network.configure", "sharing.start", "sharing.stop":
			var op control.Operation
			if out.Error == nil && json.Unmarshal(out.Result, &op) == nil && op.ID == r.ID && op.Method == r.Method {
				reply.Error = &control.Error{Code: "pending", Message: "后台已接受操作，外部控制设置已更改", OperationID: r.ID}
			}
		}
		return reply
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
	// The desktop receives the payload without the transport envelope. Sequence
	// numbers are local to this Agent and may repeat after a reconnect.
	view.AgentID = a.router.id
	if a.draining.Load() {
		view.Snapshot.Phase = "stopping"
		return view
	}
	if a.RepairRequired() {
		return view
	}
	// Attach the display preference to the copy, leaving the Core counters
	// and the immutable sample shared with automation untouched.
	if a.Settings != nil {
		view.Snapshot.RateSource = a.Settings.RateSource(view.Snapshot.Mode)
	}
	op := a.operations.Current()
	if op.State == "running" {
		switch op.Method {
		case "network.start":
			view.Snapshot.Phase = "starting"
		case "network.stop":
			view.Snapshot.Phase = "stopping"
		}
	} else if a.waitingNetwork.Load() && view.Snapshot.Phase == "stopped" && !view.Snapshot.Stale && !view.Snapshot.CleanupPending {
		view.Snapshot.Phase = "waiting_network"
	}
	return view
}

func (a *Agent) SetWaitingForNetwork(value bool) {
	if a.waitingNetwork.Swap(value) != value {
		a.state.Refresh()
	}
}

func (a *Agent) State() observe.View { return a.project(a.state.Read()) }

func (a *Agent) StateChanged() <-chan struct{} { return a.state.Changed() }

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
	// Up to 46 waits (2 quit + 16 UI + 16 CLI + 6 operation + 4 update + 2 CLI checks)
	// on the 48-connection transport. Point reads do not use these slots.
	on("agent.wait", boundedWait(2, func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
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
	}))
	on("agent.ping", get(func() bool { return true }), control.Launcher, control.Desktop)
	on("agent.quit", get(func() bool { a.host.Quit(); return true }), control.Launcher, control.Desktop)
	on("state.get", get(func() services.EngineSnapshot { return a.State().Snapshot }))
	on("state.view", get(a.State))
	on("state.wait", boundedWait(16, func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
		var since uint64
		var previousAgentID string
		if len(r.Params) == 2 {
			if err := params(r, &since, &previousAgentID); err != nil {
				return nil, err
			}
			// A reconnected bridge may be pinned to a different Agent
			// whose sequence numbers happen to match the old ones.
			if previousAgentID != a.router.id {
				since = 0
			}
		} else if err := params(r, &since); err != nil {
			return nil, err
		}
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		view := a.project(a.state.Wait(wait, since))
		if previousAgentID == view.AgentID {
			return view.HistoryAfter(since), nil
		}
		return view, nil
	}))
	on("network.start", a.network, operators...)
	on("network.stop", a.network, operators...)
	operationWaiters := make(chan struct{}, 6)
	on("operation.get", func(ctx context.Context, p control.Peer, r control.Request) (any, error) {
		var id string
		var wait bool
		if err := params(r, &id, &wait); err != nil {
			return nil, err
		}
		if wait {
			select {
			case operationWaiters <- struct{}{}:
				defer func() { <-operationWaiters }()
			default:
				// A completed result (including a lost acknowledgement)
				// is still available without tying up another connection.
				op, err := a.operations.Get(ctx, p.Role, id, false)
				if err == nil && op.State == "running" {
					return nil, control.Failure("busy", "等待操作已达上限，请稍后查询原操作")
				}
				return projectOperation(p.Role, op), err
			}
		}
		op, err := a.operations.Get(ctx, p.Role, id, wait)
		return projectOperation(p.Role, op), err
	}, operators...)
	on("operation.current", func(_ context.Context, p control.Peer, r control.Request) (any, error) {
		if err := params(r); err != nil {
			return nil, err
		}
		if p.Role == control.CLI {
			return control.LatestOperation{ID: a.operations.LatestID(p.Role)}, nil
		}
		return a.operations.Current(), nil
	}, control.Desktop, control.CLI)
	a.registerAutomation()
}

func (a *Agent) network(ctx context.Context, p control.Peer, r control.Request) (any, error) {
	if r.AgentID != a.router.id {
		return nil, control.Failure("stale", "请先核对后台身份再执行命令")
	}
	if prior, ok, err := a.operations.Lookup(p.Role, r); ok {
		return projectOperation(p.Role, prior), err
	}
	settings, revision := a.Settings.ObserveWithRevisions()
	mode := settings.Mode
	start := r.Method == "network.start"
	var stopSession string
	var desktopPlan *services.ApprovedPlan
	if start && p.Role == control.Desktop {
		var confirmation string
		if len(r.Params) == 2 {
			if err := params(r, &mode, &confirmation); err != nil {
				return nil, err
			}
		} else if err := params(r, &mode); err != nil {
			return nil, err
		}
		if mode == "tun" {
			plan, err := a.Engine.PreflightService().ConfirmedPlan(confirmation)
			if err != nil {
				return nil, control.Failure("stale", "TUN 预检与当前后台或配置不匹配，请重新预检")
			}
			desktopPlan = plan
		} else if mode != "proxy" || len(r.Params) != 1 {
			return nil, control.Failure("invalid", "不支持的聚合模式")
		}
	} else if !start && p.Role == control.CLI && len(r.Params) == 1 {
		if err := params(r, &stopSession); err != nil || stopSession == "" || len(stopSession) > 96 {
			return nil, control.Failure("invalid", "请提供启动回执中的聚合会话 ID")
		}
		snap := a.State().Snapshot
		if !activeSample(snap) || snap.SessionID != stopSession {
			return nil, control.Failure("stale", "聚合会话已结束、更换或无法确认，未请求停止")
		}
	} else if err := params(r); err != nil {
		return nil, err
	}
	submit := func(plan *services.ApprovedPlan) (control.Operation, error) {
		if a.host.CancelBoot != nil {
			a.host.CancelBoot()
		}
		return a.submit(p.Role, r, mode, plan)
	}
	if !external(p.Role) {
		return a.localCommand(ctx, func() (control.Operation, error) { return submit(desktopPlan) })
	}
	message := "停止聚合，断开当前连接并还原网络设置"
	if start {
		message = "按已保存设置启动 TUN 聚合，接管系统路由"
		if mode == "proxy" {
			message = "启动本地代理，仅开放代理端口"
			if settings.SystemProxyTakeover {
				message = "启动代理并接管 Windows 系统代理"
			}
		}
	}
	op, err := a.withApproval(ctx, p, message, revision, mode, r.Method, func(plan services.ApprovedPlan) (control.Operation, error) {
		if stopSession != "" && plan.SessionID() != stopSession {
			return control.Operation{}, control.Failure("stale", "聚合会话已更换，未请求停止")
		}
		return submit(&plan)
	})
	return projectOperation(p.Role, op), err
}

func (a *Agent) submit(role control.Role, r control.Request, mode string, expected *services.ApprovedPlan) (session.Operation, error) {
	return a.operations.Submit(role, r, func(ctx context.Context) (any, error) {
		var snap services.EngineSnapshot
		var err error
		if r.Method == "network.start" {
			snap, err = a.Engine.StartChecked(ctx, mode, expected)
		} else if expected != nil {
			snap, err = a.Engine.StopApproved(ctx, *expected)
		} else {
			snap, err = a.Engine.Stop()
		}
		if err == nil || snap.CleanupPending {
			a.state.Publish(snap)
		}
		if err != nil {
			if external(role) {
				if snap.CleanupPending {
					return nil, control.Failure("cleanup", "网络清理未完成")
				}
				return nil, operationFailure(err)
			}
			return nil, err
		}
		if external(role) {
			status := cliStatus(snap)
			if r.Method == "network.start" && expected != nil && status.SessionID != "" {
				created := status.SessionID != expected.SessionID()
				status.StartedNewSession = &created
			}
			return status, nil
		}
		snap.RateSource = a.Settings.RateSource(snap.Mode)
		return snap, nil
	})
}

// Command is for the native tray and login startup only. They take the same
// execution path and retain operation IDs, without relying on a WebView.
func (a *Agent) Command(ctx context.Context, start bool, mode string) (services.EngineSnapshot, error) {
	if a.RepairRequired() {
		return a.State().Snapshot, control.Failure("repair", "配置只读，请先修复配置")
	}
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
	if a.RepairRequired() {
		a.closing.Store(true)
		return nil
	}
	return a.shutdown(false, a.Engine.Close)
}

// TryClose is used for a user-requested exit. Keep the native tray, UI and
// control pipe available if restoring the network fails.
func (a *Agent) TryClose() error {
	if a.RepairRequired() {
		return a.Close()
	}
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
