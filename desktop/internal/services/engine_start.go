package services

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/systemproxy"
)

// A launch owns its configuration read set, side effects and cleanup. None
// of the intermediate values need to live in a long-running service field.
type startAttempt struct {
	service       *EngineService
	settings      config.Profile
	base          config.Revisions
	intent        uint64
	mode          string
	network       networkPlan
	stagedTUN     tunRuntime
	routes        *tunRoutes
	compatibility compatibilityPlan
	hello         engineclient.Hello
	startedAt     time.Time
	policy        string
	strict        bool
	takeover      bool
	external      bool
	gateHeld      bool
	recovery      bool
}

func (a *startAttempt) acquireGate(ctx context.Context) error {
	if err := a.service.acquireLifecycle(ctx); err != nil {
		return err
	}
	a.gateHeld = true
	return nil
}

func (a *startAttempt) releaseGate() {
	if a.gateHeld {
		a.service.releaseLifecycle()
		a.gateHeld = false
	}
}

func (s *EngineService) Start(mode string) (EngineSnapshot, error) {
	return s.StartContext(context.Background(), mode)
}

func (s *EngineService) StartContext(parent context.Context, mode string) (EngineSnapshot, error) {
	return s.StartChecked(parent, mode, nil)
}

// StartChecked lets the Agent bind consent to the settings
// actually presented. The check happens after we own the lifecycle gate.
func (s *EngineService) StartChecked(parent context.Context, mode string, expected *ApprovedPlan) (EngineSnapshot, error) {
	if mode != "proxy" && mode != "tun" {
		return EngineSnapshot{}, fmt.Errorf("不支持的运行模式：%s", mode)
	}
	if err := parent.Err(); err != nil {
		return EngineSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(parent, 75*time.Second)
	defer cancel()
	s.mu.Lock()
	a := startAttempt{service: s, mode: mode, intent: s.recoveryIntent}
	s.mu.Unlock()
	if err := a.acquireGate(ctx); err != nil {
		return EngineSnapshot{}, err
	}
	defer a.releaseGate()
	if expected != nil && !expected.SessionCurrent(s) {
		return EngineSnapshot{}, config.ErrPlanChanged
	}
	s.mu.Lock()
	pending := s.recovery.pending
	s.mu.Unlock()
	if pending != "" {
		return EngineSnapshot{}, fmt.Errorf("请先重试恢复网络设置：%s", pending)
	}
	// Duplicate callers must never take down a working pool or reset its
	// recovery eligibility while asking for the same mode.
	if s.client.Hello().ProtocolVersion != 0 {
		var status engineStatusResult
		if err := s.client.Request(ctx, "engine.status", nil, &status); err != nil {
			return EngineSnapshot{}, err
		}
		if status.CleanupPending {
			return EngineSnapshot{}, errors.New("请先重试恢复网络设置")
		}
		if status.Engine.State == "running" || status.Engine.State == "degraded" {
			s.mu.Lock()
			activeMode := s.runtimeBindingMode
			s.mu.Unlock()
			if activeMode == "" {
				activeMode = s.settings.Observation().Mode
			}
			if activeMode != mode {
				return EngineSnapshot{}, errors.New("请先停止聚合再切换运行模式")
			}
			return s.Snapshot()
		}
	}
	s.mu.Lock()
	if err := a.checkIntentLocked(ctx); err != nil {
		s.mu.Unlock()
		return EngineSnapshot{}, err
	}
	if s.preflightCancel != nil {
		s.mu.Unlock()
		return EngineSnapshot{}, errors.New("正在进行 TUN 启动检查，请稍后重试")
	}
	// Approval to start does not include canceling a prior session's
	// pending recovery. Only local retries and explicit Stop may retire it.
	if expected != nil && s.runtimeBindingRecovery != nil {
		s.mu.Unlock()
		return EngineSnapshot{}, errors.New("网卡绑定正在恢复，请稍后重试或先停止聚合")
	}
	s.cancelRuntimeBindingRefreshLocked()
	a.intent = s.recoveryIntent
	s.mu.Unlock()
	return a.launch(ctx, expected)
}

func (s *EngineService) startLocked(ctx context.Context, mode string) (EngineSnapshot, error) {
	s.mu.Lock()
	a := startAttempt{service: s, mode: mode, intent: s.recoveryIntent, gateHeld: true, recovery: true}
	s.mu.Unlock()
	return a.launch(ctx, nil)
}

func (a *startAttempt) launch(ctx context.Context, expected *ApprovedPlan) (snapshot EngineSnapshot, returnErr error) {
	s, mode := a.service, a.mode
	if err := ctx.Err(); err != nil {
		return EngineSnapshot{}, err
	}
	cfg, base := s.settings.Read()
	a.external = expected != nil && expected.preflight == nil
	if expected != nil && (!base.SamePlan(expected.Revisions, mode) ||
		(a.external && (cfg.DisableExternalControl || cfg.DisableCLINetwork || base.Automation != expected.Automation)) ||
		(expected.preflight != nil && mode != "tun") ||
		(mode == "tun" && !expected.RemotePlanCurrent(s.settings))) {
		return EngineSnapshot{}, config.ErrPlanChanged
	}
	a.settings, a.base = cfg, base
	if cfg.BlockedDomainBypass && s.blockedDomains != nil && s.blockedDomains.loadErr != nil {
		return EngineSnapshot{}, s.blockedDomains.loadErr
	}
	a.takeover = shouldTakeOverSystemProxy(mode, cfg)
	if err := a.begin(); err != nil {
		return EngineSnapshot{}, err
	}
	defer a.end()
	var inspection tunStartInspection
	if mode == "tun" {
		var err error
		inspection, err = a.inspectTUN(ctx)
		if err != nil {
			return EngineSnapshot{}, err
		}
	}
	if err := a.check(ctx); err != nil {
		return EngineSnapshot{}, err
	}
	available, err := s.scanForChange(ctx, a)
	if err != nil {
		return EngineSnapshot{}, err
	}
	if a.external && !expected.Adapters.Matches(available) {
		return EngineSnapshot{}, config.ErrPlanChanged
	}
	if a.network, err = planForStart(cfg, available, mode == "tun"); err != nil {
		return EngineSnapshot{}, err
	}
	if mode == "tun" && expected != nil && expected.remoteDigest != a.network.remoteDigest {
		return EngineSnapshot{}, config.ErrPlanChanged
	}
	if mode == "tun" && !inspection.valid(s.tun.now(), a.network) {
		return EngineSnapshot{}, errors.New("TUN 预检已过期或网卡绑定发生变化，请重新检查后启动")
	}
	if expected != nil && expected.preflight != nil && !expected.preflight.confirms(a.network, inspection.snapshot) {
		return EngineSnapshot{}, fmt.Errorf("TUN 出口或风险提示已变化，请重新预检：%w", config.ErrPlanChanged)
	}
	if err := a.check(ctx); err != nil {
		return EngineSnapshot{}, err
	}
	finishLog := a.openLog()
	defer func() { finishLog(returnErr) }()
	if mode == "tun" {
		if err = a.applyPreflight(inspection); err != nil {
			return EngineSnapshot{}, err
		}
	}
	if err = a.check(ctx); err != nil {
		return EngineSnapshot{}, err
	}
	if err = a.connect(ctx); err != nil {
		return EngineSnapshot{}, err
	}
	payload, err := a.payload()
	if err != nil {
		return EngineSnapshot{}, err
	}
	if err = a.check(ctx); err != nil {
		return EngineSnapshot{}, err
	}

	// A missing reply to engine.start does not prove it had no effect.
	// The same recovery path covers an ambiguous launch, cancellation during
	// TUN setup, a failed proxy claim and a failed final settings write.
	s.recordStartStage("engine_starting", nil)
	tx := coreLaunch{request: s.client.Request, mode: mode}
	err = tx.run(ctx, payload, func(started engineStartResult) error {
		if err := a.confirmListeners(started); err != nil {
			return err
		}
		a.startedAt = started.StartedAt
		s.recordStartStage("engine_started", nil)
		if err := a.check(ctx); err != nil {
			return err
		}
		if mode == "tun" {
			if err := a.startTUN(ctx, started); err != nil {
				return err
			}
		} else if a.takeover {
			guard, err := systemproxy.Arm()
			if err != nil {
				return err
			}
			s.recovery.guard = guard
			tx.restoreProxy = s.restoreOwnedProxy
			if err := guard.TakeOver(cfg.HTTPPort, cfg.SOCKSPort); err != nil {
				return err
			}
			go s.watchProxyGuard(guard, func() (proxyGuard, error) { return guard.Rearm() })
		} else if s.logs != nil {
			s.logs.RecordEvent("system_proxy", "takeover_skipped", map[string]any{"http_port": cfg.HTTPPort, "socks_port": cfg.SOCKSPort})
		}
		if err := a.check(ctx); err != nil {
			return err
		}
		commit := s.settings.CommitStart
		if a.external {
			commit = s.settings.CommitApprovedStart
		}
		if err := commit(a.base, a.mode); err != nil {
			return err
		}
		// The profile flush can overlap Stop. Keep the final ownership
		// check inside coreLaunch, where failure still releases resources.
		committed, err := a.publish(ctx)
		snapshot = committed
		return err
	})
	if err != nil {
		if tx.cleanupErr != nil {
			s.mu.Lock()
			s.recovery.pending = tx.cleanupErr.Error()
			s.mu.Unlock()
			return cleanupSnapshot(s.settings.Observation(), a.hello, tx.cleanupErr.Error()), err
		}
		return EngineSnapshot{}, err
	}
	return snapshot, nil
}

func (a *startAttempt) checkIntentLocked(ctx context.Context) error {
	if a.service.closing || a.service.recoveryIntent != a.intent {
		return context.Canceled
	}
	return ctx.Err()
}

func (a *startAttempt) check(ctx context.Context) error {
	a.service.mu.Lock()
	err := a.checkIntentLocked(ctx)
	a.service.mu.Unlock()
	if err != nil {
		return err
	}
	if err := a.routes.check(); err != nil {
		return err
	}
	r := a.service.settings.Revisions()
	if !r.SamePlan(a.base, a.mode) || (a.external && r.Automation != a.base.Automation) {
		return config.ErrPlanChanged
	}
	return nil
}

func (a *startAttempt) begin() error {
	s := a.service
	var previous *tunRoutes
	defer func() { previous.close() }()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return errors.New("HypoMux 正在退出")
	}
	if s.recovery.pending != "" {
		return fmt.Errorf("请先重试恢复网络设置：%s", s.recovery.pending)
	}
	if a.takeover && s.hostElevated && !s.elevatedProxySafe {
		return errors.New("管理员兼容模式已阻止系统代理接管。无法确认当前账户是桌面登录用户，可关闭系统代理接管，仅使用本地代理端口。")
	}
	if s.recoveryIntent != a.intent {
		return context.Canceled
	}
	if s.preflightCancel != nil {
		return errors.New("正在进行 TUN 启动检查，请稍后重试")
	}
	s.resetCompatibilityLocked()
	a.strict = a.settings.StrictRoute && !s.compatibility.wfpFallback
	s.recovery.disconnected = ""
	s.recovery.notice = ""
	s.domainSyncFailed = false
	s.recovery.protectionNotice = ""
	s.beginTransitionLocked("starting")
	previous = s.clearTUNResourcesLocked()
	a.policy = a.settings.DNSPolicy
	if a.mode == "tun" && s.compatibility.dnsFallback && a.policy != "dot" && a.policy != "custom" {
		a.policy = "off"
	}
	return nil
}

// Keep the reservation until the transition is retired. A cancellation may
// finish without reacquiring the gate, while Stop owns it for cleanup.
func (a *startAttempt) end() {
	s := a.service
	// Commit transfers ownership. Every failure path, including a failed
	// settings flush or ambiguous activation, reaps the remaining workers.
	a.routes.close()
	// Automatic recovery owns a larger transaction. Return its lease even
	// if the inspection failed, so it can finish its own cleanup in order.
	if a.recovery && !a.gateHeld {
		s.lifecycleGate <- struct{}{}
		a.gateHeld = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.preflightCancel = nil
	if s.transitionPhase == "starting" {
		s.transitionPhase = ""
	}
}

func (a *startAttempt) openLog() func(error) {
	s, mode, settings, selected := a.service, a.mode, a.settings, a.network.bindings
	if s.logs == nil {
		return func(error) {}
	}
	names := make([]string, 0, len(selected))
	for _, adapter := range selected {
		names = append(names, adapter.Name)
	}
	logOwned := s.logs.Start(mode, names, map[string]any{
		"socks_port":            settings.SOCKSPort,
		"http_port":             settings.HTTPPort,
		"system_proxy_takeover": settings.SystemProxyTakeover,
		"weighted":              settings.Weighted,
		"strategy":              config.EffectiveStrategy(settings),
		"dns_policy":            settings.DNSPolicy,
		"dns_egress_mode":       settings.DNSEgressMode,
	})
	s.logs.RecordEvent("engine", "start_requested", map[string]any{
		"mode": mode, "adapters": names,
	})
	return func(returnErr error) {
		if returnErr == nil {
			return
		}
		s.logs.RecordEvent("engine", "start_failed", map[string]any{"message": returnErr.Error()})
		if logOwned {
			s.logs.Finish("start_failed")
		}
	}
}

type tunStartInspection struct {
	snapshot        TunPreflightSnapshot
	reused          bool
	selected        AdapterConsent
	dnsID, bypassID string
	remoteDigest    string
	approvedSlots   map[string]string
}

func (p tunStartInspection) valid(now time.Time, plan networkPlan) bool {
	age := now.Sub(p.snapshot.CheckedAt)
	return age >= 0 && age <= startupPreflightReuseWindow && p.matches(plan)
}

func inspectionForPlan(plan networkPlan) tunStartInspection {
	return tunStartInspection{
		selected: PinAdapterConsent(plan.bindings),
		dnsID:    plan.dns.Adapter.ID, bypassID: plan.bypass.Adapter.ID,
		remoteDigest:  plan.remoteDigest,
		approvedSlots: maps.Clone(plan.approvedSlots),
	}
}

func (p tunStartInspection) matches(plan networkPlan) bool {
	return p.dnsID == plan.dns.Adapter.ID && p.bypassID == plan.bypass.Adapter.ID &&
		p.remoteDigest == plan.remoteDigest && maps.Equal(p.approvedSlots, plan.approvedSlots) && p.selected.Matches(plan.bindings)
}

func (p tunStartInspection) confirms(plan networkPlan, current TunPreflightSnapshot) bool {
	return p.matches(plan) && p.snapshot.Ready && current.Ready &&
		p.snapshot.EffectiveStrictRoute == current.EffectiveStrictRoute &&
		slices.Equal(p.snapshot.Issues, current.Issues) &&
		slices.Equal(p.snapshot.NetworkRisks, current.NetworkRisks)
}

// A pending check is cancellable by both the operation context and a direct
// Stop. Only the attempt that registered it may return the check to idle.
func (a *startAttempt) inspectTUN(parent context.Context) (tunStartInspection, error) {
	s := a.service
	if s.tun == nil {
		return tunStartInspection{}, errors.New("TUN 启动前检查服务未注册；系统网络未修改")
	}
	s.mu.Lock()
	if err := a.checkIntentLocked(parent); err != nil {
		s.mu.Unlock()
		return tunStartInspection{}, err
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	s.preflightCancel = cancel
	s.mu.Unlock()
	a.releaseGate()
	available, err := s.scanForChange(ctx, a)
	if err != nil {
		return tunStartInspection{}, err
	}
	plan, err := planForStart(a.settings, available, true)
	if err != nil {
		return tunStartInspection{}, err
	}
	if err := a.check(ctx); err != nil {
		return tunStartInspection{}, err
	}
	check := inspectionForPlan(plan)
	check.snapshot, check.reused = s.tun.consumeRecentPreflight(plan.bindings, plan.approvedSlots)
	if !check.reused {
		check.snapshot, err = s.tun.evaluateSelected(ctx, a.settings, plan.bindings, nil, nil)
		if err != nil {
			return tunStartInspection{}, err
		}
	}
	a.compatibility = detectCompatibilityPlan()
	if err := a.acquireGate(ctx); err != nil {
		return tunStartInspection{}, err
	}
	return check, ctx.Err()
}

func (a *startAttempt) applyPreflight(check tunStartInspection) error {
	s, dnsEgress, compatibility := a.service, a.network.dns, a.compatibility
	preflight, reusedPreflight := check.snapshot, check.reused
	if s.logs != nil {
		s.logs.RecordEvent("tun_dns", "egress_resolved", map[string]any{
			"mode":       dnsEgress.Mode,
			"source":     dnsEgress.Source,
			"adapter_id": dnsEgress.Adapter.ID,
			"adapter":    dnsEgress.Adapter.Name,
			"ambiguous":  dnsEgress.Ambiguous,
			"detail":     dnsEgress.Detail,
		})
	}
	a.strict = a.strict && preflight.EffectiveStrictRoute
	if s.logs != nil {
		s.logs.RecordEvent("tun_preflight", "completed", map[string]any{
			"reused":                     reusedPreflight,
			"ready":                      preflight.Ready,
			"host_elevated":              preflight.HostElevated,
			"privilege_broker_available": preflight.PrivilegeBrokerAvailable,
			"wfp_ready":                  preflight.WFPReady,
			"strict_route_requested":     preflight.StrictRouteRequested,
			"effective_strict_route":     preflight.EffectiveStrictRoute,
			"foreign_tun":                preflight.ForeignTUN,
			"shared_gateway_risks":       preflight.SharedGatewayRisks,
			"network_risks":              preflight.NetworkRisks,
			"issues":                     preflight.Issues,
		})
		s.logs.RecordEvent("tun_compatibility", "resolved", map[string]any{
			"process_names": compatibility.ProcessNames,
			"process_paths": compatibility.ProcessPaths,
			"detected":      compatibility.Detected,
		})
	}
	if blocker := firstTunBlocker(preflight); blocker != nil {
		return fmt.Errorf("TUN 预检阻止启动：%w", blocker)
	}
	return nil
}

func (a *startAttempt) connect(ctx context.Context) error {
	s, mode, settings := a.service, a.mode, a.settings
	var err error
	var hello engineclient.Hello
	s.recordStartStage("core_connecting", map[string]any{"elevated": mode == "tun"})
	if mode == "tun" {
		hello, err = s.client.EnsureElevated(ctx)
	} else {
		hello, err = s.client.Ensure(ctx)
	}
	if err != nil {
		s.recordStartStage("core_connect_failed", map[string]any{
			"message": err.Error(), "launch": s.client.LastLaunchReport(),
		})
		return err
	}
	if (config.EffectiveStrategy(settings) == "elastic-throughput" || config.EffectiveStrategy(settings) == "adaptive-throughput" || config.EffectiveStrategy(settings) == "latency-first") && !slices.Contains(hello.SchedulingStrategies, config.EffectiveStrategy(settings)) {
		return errors.New("当前 Core 不支持所选调度策略，请更新核心或选择轮询")
	}
	if settings.SteamCDNEnabled && !slices.Contains(hello.Capabilities, "steam_cdn.configure") {
		return errors.New("当前 Core 不支持 Steam 下载优选，请更新核心或关闭此功能")
	}
	s.recordStartStage("core_connected", map[string]any{
		"version": hello.EngineVersion, "elevated": hello.Elevated,
		"launcher": hello.Launcher, "fallback": hello.Fallback,
		"launch": s.client.LastLaunchReport(),
	})
	a.hello = hello
	return nil
}

func coreModeName(mode string) string {
	if mode == "tun" {
		return "tun_tcp_pool"
	}
	return mode
}

func (a *startAttempt) payload() (map[string]any, error) {
	s, mode, settings, plan, hello := a.service, a.mode, a.settings, a.network, a.hello
	features := hello.ModeFeatures[coreModeName(mode)]
	if (settings.DNSSequential || settings.DNSCustomFirst) && !slices.Contains(features, "dns_priority") {
		return nil, errors.New("当前 Core 不支持 DNS 优先级，请更新核心后重试")
	}
	startPayload := map[string]any{
		"mode": coreModeName(mode), "listen_host": "127.0.0.1", "weighted": settings.Weighted, "strategy": config.EffectiveStrategy(settings),
		"connect_timeout_ms": 6000,
		"dns": map[string]any{
			"policy": a.policy, "legacy_servers": config.DNSServers(settings), "doh_servers": settings.DoHServers, "dot_servers": settings.DoTServers,
			"sequential": settings.DNSSequential, "custom_first": settings.DNSCustomFirst,
			"cache_ttl_ms": 60000, "query_timeout_ms": 4000,
		},
		"adapters":                engineAdapters(plan.bindings),
		"steam_cdn_enabled":       settings.SteamCDNEnabled,
		"domain_isolation":        settings.BlockedDomainBypass,
		"domain_isolation_expiry": settings.BlockedDomainExpiry,
	}
	if !settings.Local.Empty() {
		if settings.Local.GameMode && !hello.GameMode {
			return nil, errors.New("当前 Core 不支持游戏优化，请更新核心或在聚合策略中关闭游戏优化")
		}
		if !hello.LocalPolicy {
			return nil, errors.New("当前 Core 不支持本地聚合策略，请更新核心或清空自定义策略")
		}
		local, err := s.localPolicyPayload(settings.Local, plan.bindings, mode == "proxy")
		if err != nil {
			return nil, err
		}
		startPayload["local_policy"] = local
	}
	if settings.BlockedDomainBypass && s.blockedDomains != nil {
		snapshot, err := s.blockedDomains.List()
		if err != nil {
			return nil, err
		}
		seeds := make([]map[string]any, 0, len(snapshot.Entries))
		for _, entry := range snapshot.Entries {
			expiresAt := entry.ExpiresAt
			if entry.Permanent {
				expiresAt = time.Now().AddDate(100, 0, 0)
			}
			seeds = append(seeds, map[string]any{
				"adapter": entry.Adapter, "domain": entry.Domain, "expires_at": expiresAt,
			})
		}
		startPayload["domain_quarantines"] = seeds
	}
	if mode == "proxy" {
		startPayload["socks_port"] = settings.SOCKSPort
		startPayload["http_port"] = settings.HTTPPort
	} else {
		if err := plan.setChannels(startPayload, features); err != nil {
			return nil, err
		}
	}
	return startPayload, nil
}

func (a *startAttempt) publish(ctx context.Context) (EngineSnapshot, error) {
	s, mode, settings, hello := a.service, a.mode, a.settings, a.hello
	s.mu.Lock()
	if err := a.checkIntentLocked(ctx); err != nil {
		s.mu.Unlock()
		return EngineSnapshot{}, err
	}
	if err := a.routes.check(); err != nil {
		s.mu.Unlock()
		return EngineSnapshot{}, err
	}
	s.throughput.Reset()
	s.lastCDNLog = time.Time{}
	s.lastPerformanceLog = time.Time{}
	s.activeTUN = a.stagedTUN
	s.activeTUN.routes, a.routes = a.routes, nil
	if mode == "tun" {
		s.activeTUN.traffic = startTUNTraffic(s.activeTUN.clash)
		s.activeTUN.lastCheck = time.Now()
	}
	s.rememberRuntimeBindingsLocked(mode, a.network.bindings, a.network.dns.Adapter)
	session := "session-" + rand.Text()
	s.runtimeSession = session
	s.runtimeLocal = settings.Local.Clone()
	s.runtimeDomainIsolation = settings.BlockedDomainBypass
	s.runtimeProxy = nil
	var proxy *ProxySession
	if mode == "proxy" {
		committed := ProxySession{HTTPPort: settings.HTTPPort, SOCKSPort: settings.SOCKSPort, SystemProxyTakeover: a.takeover}
		s.runtimeProxy = &committed
		snapshot := committed
		proxy = &snapshot
	}
	generation := s.runtimeGeneration
	ipv4Only := s.activeTUN.ipv4OnlyFallback
	connectivity := s.activeTUN.connectivityState()
	connectivityNotice := withTUNFallbackNotice(s.activeTUN.notice, ipv4Only)
	s.mu.Unlock()
	if mode == "tun" {
		s.recordTUNNetworkEnvironment(true, generation)
	}
	if mode == "tun" && a.strict {
		_ = s.settings.ClearWFPCompatibilityFailure()
	}
	if s.logs != nil {
		s.logs.RecordEvent("engine", "started", map[string]any{
			"mode": mode, "core_version": hello.EngineVersion, "elevated": hello.Elevated,
			"effective_dns_policy": a.policy,
		})
	}
	return EngineSnapshot{
		Phase: "running", Reason: connectivityNotice, Mode: mode, Weighted: settings.Weighted, Strategy: config.EffectiveStrategy(settings), CoreConnected: true,
		CoreVersion: hello.EngineVersion, CoreElevated: hello.Elevated, SampledAt: time.Now(), ActiveProxy: proxy,
		IPv4OnlyFallback: ipv4Only, StartedAt: a.startedAt, TUNConnectivity: connectivity, SessionID: session,
	}, nil
}
