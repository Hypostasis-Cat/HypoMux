package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

// A launch owns its configuration read set, side effects and cleanup. None
// of the intermediate values need to live in a long-running service field.
type startAttempt struct {
	service       *EngineService
	settings      AppSettings
	base          SettingsRevisions
	mode          string
	network       networkPlan
	compatibility compatibilityPlan
	hello         engineclient.Hello
	policy        string
	strict        bool
	takeover      bool
	external      bool
}

func (s *EngineService) Start(mode string) (EngineSnapshot, error) {
	return s.StartContext(context.Background(), mode)
}

func (s *EngineService) StartContext(parent context.Context, mode string) (EngineSnapshot, error) {
	return s.StartChecked(parent, mode, nil)
}

// StartChecked lets the automation boundary bind consent to the settings
// actually presented. The check happens after we own the lifecycle gate.
func (s *EngineService) StartChecked(parent context.Context, mode string, expected *SettingsRevisions) (EngineSnapshot, error) {
	if mode != "proxy" && mode != "tun" {
		return EngineSnapshot{}, fmt.Errorf("不支持的运行模式：%s", mode)
	}
	if err := parent.Err(); err != nil {
		return EngineSnapshot{}, err
	}
	ctx, cancel := context.WithTimeout(parent, 75*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return EngineSnapshot{}, err
	}
	defer s.releaseLifecycle()
	// Duplicate callers must never take down a working pool or reset its
	// recovery eligibility while asking for the same mode.
	if s.client.Hello().ProtocolVersion != 0 {
		var status engineStatusResult
		if err := s.client.Request(ctx, "engine.status", nil, &status); err != nil {
			return EngineSnapshot{}, err
		}
		if status.Engine.State == "running" || status.Engine.State == "degraded" {
			if s.settings.Cached().Mode != mode {
				return EngineSnapshot{}, errors.New("请先停止聚合再切换运行模式")
			}
			return s.Snapshot()
		}
	}
	s.cancelRuntimeBindingRefresh()
	return s.launch(ctx, mode, expected)
}

func (s *EngineService) startLocked(ctx context.Context, mode string) (EngineSnapshot, error) {
	return s.launch(ctx, mode, nil)
}

// The caller owns lifecycleGate across the whole transaction.
func (s *EngineService) launch(ctx context.Context, mode string, expected *SettingsRevisions) (snapshot EngineSnapshot, returnErr error) {
	if err := ctx.Err(); err != nil {
		return EngineSnapshot{}, err
	}
	cfg, base := s.settings.Read()
	if expected != nil && (cfg.DisableExternalControl || base.Automation != expected.Automation || !base.SamePlan(*expected, mode)) {
		return EngineSnapshot{}, errPlanChanged
	}
	a := startAttempt{service: s, settings: cfg, base: base, mode: mode, external: expected != nil, takeover: shouldTakeOverSystemProxy(mode, cfg)}
	if err := a.begin(); err != nil {
		return EngineSnapshot{}, err
	}
	defer s.clearTransition("starting")
	available, err := s.availableRuntimeAdapters()
	if err != nil {
		return EngineSnapshot{}, err
	}
	if a.network, err = planForStart(cfg, available, mode == "tun"); err != nil {
		return EngineSnapshot{}, err
	}
	finishLog := a.openLog()
	defer func() { finishLog(returnErr) }()
	if mode == "tun" {
		if err = a.preflight(); err != nil {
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
		s.recordStartStage("engine_started", nil)
		if err := a.check(ctx); err != nil {
			return err
		}
		if mode == "tun" {
			if err := a.startTUN(ctx, started); err != nil {
				return err
			}
		} else if a.takeover {
			tx.restoreProxy = s.restoreOwnedProxy
			if err := enableSystemProxy(cfg.HTTPPort, cfg.SOCKSPort); err != nil {
				return err
			}
		} else if s.logs != nil {
			s.logs.RecordEvent("system_proxy", "takeover_skipped", map[string]any{"http_port": cfg.HTTPPort, "socks_port": cfg.SOCKSPort})
		}
		if err := a.check(ctx); err != nil {
			return err
		}
		return s.settings.commitStart(a.base, a.mode)
	})
	if err != nil {
		s.resetTUNResources()
		return EngineSnapshot{}, err
	}
	return a.publish()
}

func (a *startAttempt) check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r := a.service.settings.Revisions()
	if !r.SamePlan(a.base, a.mode) || (a.external && r.Automation != a.base.Automation) {
		return errPlanChanged
	}
	return nil
}

func (a *startAttempt) begin() error {
	s := a.service
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tunConnectivityNotice = ""
	s.ipv4OnlyFallback = false
	if s.closing {
		return errors.New("HypoMux 正在退出")
	}
	if s.proxyRecoveryError != "" {
		recoveryError := s.proxyRecoveryError
		return fmt.Errorf("系统代理状态尚未安全恢复：%s", recoveryError)
	}
	if a.takeover && s.hostElevated && !s.elevatedProxySafe {
		detail := s.hostPrivilegeDetail
		if detail == "" {
			detail = "无法验证管理员进程与当前桌面用户属于同一身份"
		}
		return fmt.Errorf("管理员兼容模式已阻止系统代理：%s；请恢复普通权限后重试", detail)
	}
	if !s.compatRestarting && !s.runtimeBindingRefresh {
		s.dnsFallbackApplied = false
		s.wfpFallbackApplied = false
		s.compatibilityNotice = ""
	}
	a.strict = a.settings.StrictRoute && !s.wfpFallbackApplied
	s.coreFailure = ""
	s.transitionPhase = "starting"
	s.clashAPI = clashAPIConfig{}
	a.policy = a.settings.DNSPolicy
	if a.mode == "tun" && s.dnsFallbackApplied && a.policy != "dot" && a.policy != "custom" {
		a.policy = "off"
	}
	return nil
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
		"strategy":              effectiveSchedulingStrategy(settings),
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

func (a *startAttempt) preflight() error {
	s, dnsEgress, selected := a.service, a.network.dns, a.network.bindings
	compatibility := detectCompatibilityPlan()
	a.compatibility = compatibility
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
	if s.tun == nil {
		return errors.New("TUN 启动前检查服务未注册；系统网络未修改")
	}
	preflight, reusedPreflight := s.tun.consumeRecentPreflight(selected)
	if !reusedPreflight {
		preflight = s.tun.checkSelected(selected)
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
	if (effectiveSchedulingStrategy(settings) == "adaptive-throughput" || effectiveSchedulingStrategy(settings) == "latency-first") && !slices.Contains(hello.SchedulingStrategies, effectiveSchedulingStrategy(settings)) {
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

func (a *startAttempt) payload() (map[string]any, error) {
	s, mode, settings, plan, hello := a.service, a.mode, a.settings, a.network, a.hello
	startPayload := map[string]any{
		"mode": mode, "listen_host": "127.0.0.1", "weighted": settings.Weighted, "strategy": effectiveSchedulingStrategy(settings),
		"connect_timeout_ms": 6000,
		"dns": map[string]any{
			"policy": a.policy, "legacy_servers": settingsDNSServers(settings), "doh_servers": settings.DoHServers, "dot_servers": settings.DoTServers,
			"cache_ttl_ms": 60000, "query_timeout_ms": 4000,
		},
		"adapters":                engineAdapters(plan.bindings),
		"steam_cdn_enabled":       settings.SteamCDNEnabled,
		"domain_isolation":        settings.BlockedDomainBypass,
		"domain_isolation_expiry": settings.BlockedDomainExpiry,
	}
	if settings.BlockedDomainBypass && s.blockedDomains != nil {
		if snapshot, snapshotErr := s.blockedDomains.List(); snapshotErr == nil {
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
	}
	if mode == "proxy" {
		startPayload["mode"] = "proxy"
		startPayload["socks_port"] = settings.SOCKSPort
		startPayload["http_port"] = settings.HTTPPort
	} else {
		startPayload["mode"] = "tun_tcp_pool"
		if err := plan.setChannels(startPayload, hello.ModeFeatures["tun_tcp_pool"]); err != nil {
			return nil, err
		}
	}
	return startPayload, nil
}

func (a *startAttempt) publish() (EngineSnapshot, error) {
	s, mode, settings, hello := a.service, a.mode, a.settings, a.hello
	s.mu.Lock()
	s.last = telemetrySample{}
	s.lastCDNLog = time.Time{}
	s.lastPerformanceLog = time.Time{}
	s.lastTUNHealthCheck = time.Now()
	s.rememberRuntimeBindingsLocked(mode, a.network.bindings, a.network.dns.Adapter)
	connectivityNotice := s.tunConnectivityNotice
	s.mu.Unlock()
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
		Phase: "running", Reason: connectivityNotice, Mode: mode, Weighted: settings.Weighted, Strategy: effectiveSchedulingStrategy(settings), CoreConnected: true,
		CoreVersion: hello.EngineVersion, CoreElevated: hello.Elevated, SampledAt: time.Now(),
	}, nil
}
