package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

type engineState struct {
	State          string    `json:"state"`
	Sequence       uint64    `json:"sequence"`
	StateChangedAt time.Time `json:"state_changed_at"`
	Reason         string    `json:"reason,omitempty"`
}

const ipv4TUNFallbackNotice = "提示：TUN IPv6 地址配置失败，当前仅接管 IPv4 流量。"

func withTUNFallbackNotice(reason string, ipv4Only bool) string {
	if ipv4Only {
		return strings.TrimSpace(ipv4TUNFallbackNotice + " " + reason)
	}
	return reason
}

type engineStatusResult struct {
	Proxy *struct {
		Telemetry *telemetryResult `json:"telemetry"`
	} `json:"proxy"`
	Engine engineState `json:"engine"`
}

type engineEndpoints struct {
	SOCKS    string            `json:"socks,omitempty"`
	HTTP     string            `json:"http,omitempty"`
	Channels map[string]string `json:"channels,omitempty"`
}

type engineStartResult struct {
	State     engineState     `json:"state"`
	Mode      string          `json:"mode"`
	Endpoints engineEndpoints `json:"endpoints"`
}

type tunStatus struct {
	State     string `json:"state"`
	LastError string `json:"last_error,omitempty"`
}

type tunLifecycleResult struct {
	Accepted              bool      `json:"accepted"`
	RecoveredStaleAdapter bool      `json:"recovered_stale_adapter"`
	IPv4OnlyFallback      bool      `json:"ipv4_only_fallback"`
	Tun                   tunStatus `json:"tun"`
}

type adapterTelemetry struct {
	Name        string              `json:"name"`
	Connections int                 `json:"connections"`
	BytesUp     int64               `json:"bytes_up"`
	BytesDown   int64               `json:"bytes_down"`
	HealthState string              `json:"health_state"`
	IPv4Health  FamilyRuntimeHealth `json:"ipv4_health,omitempty"`
	IPv6Health  FamilyRuntimeHealth `json:"ipv6_health,omitempty"`
	HealthFails int64               `json:"health_failures"`
	HealthOK    int64               `json:"health_successes"`
}

type connectionTelemetry struct {
	ID        uint64    `json:"id"`
	Protocol  string    `json:"protocol"`
	Channel   string    `json:"channel,omitempty"`
	Client    string    `json:"client"`
	Listener  string    `json:"listener,omitempty"`
	Target    string    `json:"target,omitempty"`
	Remote    string    `json:"remote,omitempty"`
	Adapter   string    `json:"adapter,omitempty"`
	StartedAt time.Time `json:"started_at"`
	BytesUp   int64     `json:"bytes_up"`
	BytesDown int64     `json:"bytes_down"`
}

type telemetryResult struct {
	Scheduling struct {
		Strategy             string `json:"strategy"`
		EffectiveTCPStrategy string `json:"effective_tcp_strategy"`
		UDPStrategy          string `json:"udp_strategy"`
		UDPState             string `json:"udp_state"`
	} `json:"scheduling"`
	SteamCDN          SteamCDNStatus        `json:"steam_cdn"`
	StartedAt         time.Time             `json:"started_at"`
	SampledAt         time.Time             `json:"sampled_at"`
	TCPProfile        string                `json:"tcp_profile,omitempty"`
	UDPProfile        string                `json:"udp_profile,omitempty"`
	Adapters          []adapterTelemetry    `json:"adapters"`
	Connections       []connectionTelemetry `json:"active_connections"`
	DomainQuarantines []struct {
		Adapter   string    `json:"adapter"`
		Domain    string    `json:"domain"`
		Evidence  int       `json:"evidence"`
		ExpiresAt time.Time `json:"expires_at"`
	} `json:"domain_quarantines"`
	DomainIsolationExpiry *bool `json:"domain_isolation_expiry"`
	Total                 struct {
		Connections int   `json:"connections"`
		BytesUp     int64 `json:"bytes_up"`
		BytesDown   int64 `json:"bytes_down"`
	} `json:"total"`
}

type AdapterRuntime struct {
	ID          string              `json:"id"`
	DownloadBPS float64             `json:"download_bps"`
	UploadBPS   float64             `json:"upload_bps"`
	Connections int                 `json:"connections"`
	BytesDown   int64               `json:"bytes_down"`
	BytesUp     int64               `json:"bytes_up"`
	HealthState string              `json:"health_state"`
	IPv4Health  FamilyRuntimeHealth `json:"ipv4_health,omitempty"`
	IPv6Health  FamilyRuntimeHealth `json:"ipv6_health,omitempty"`
}

type FamilyRuntimeHealth struct {
	State               string `json:"state"`
	Successes           uint64 `json:"successes"`
	Failures            uint64 `json:"failures"`
	ConsecutiveFailures int    `json:"consecutive_failures"`
}

type EngineSnapshot struct {
	StartedAt        time.Time        `json:"started_at"`
	Stale            bool             `json:"stale,omitempty"`
	Phase            string           `json:"phase"`
	Mode             string           `json:"mode"`
	Strategy         string           `json:"strategy,omitempty"`
	Weighted         bool             `json:"weighted"`
	Reason           string           `json:"reason,omitempty"`
	CoreConnected    bool             `json:"core_connected"`
	CoreVersion      string           `json:"core_version,omitempty"`
	CoreElevated     bool             `json:"core_elevated"`
	DownloadBPS      float64          `json:"download_bps"`
	UploadBPS        float64          `json:"upload_bps"`
	Connections      int              `json:"connections"`
	SessionBytes     int64            `json:"session_bytes"`
	TCPProfile       string           `json:"tcp_profile,omitempty"`
	IPv4OnlyFallback bool             `json:"ipv4_only_fallback,omitempty"`
	Adapters         []AdapterRuntime `json:"adapters"`
	SampledAt        time.Time        `json:"sampled_at"`
}

type WFPRepairResult struct {
	Elevated        bool   `json:"elevated"`
	BFERunning      bool   `json:"bfe_running"`
	EngineReady     bool   `json:"engine_ready"`
	RepairAttempted bool   `json:"repair_attempted"`
	Repaired        bool   `json:"repaired"`
	Detail          string `json:"detail,omitempty"`
}

type HostPrivilegeCompatibility struct {
	Elevated  bool
	ProxySafe bool
	Detail    string
}

type telemetrySample struct {
	startedAt    time.Time
	at           time.Time
	down         int64
	up           int64
	adapters     map[string][2]int64
	downloadBPS  float64
	uploadBPS    float64
	adapterRates map[string][2]float64
}

type EngineService struct {
	hotspot                *hotspotSession
	hotspotStart           *hotspotStart
	mu                     sync.Mutex
	lifecycleGate          chan struct{}
	transitionPhase        string
	client                 *engineclient.Client
	settings               *SettingsService
	adapters               *AdapterService
	logs                   *SupportLogStore
	tun                    *TunService
	last                   telemetrySample
	lastCDNLog             time.Time
	lastPerformanceLog     time.Time
	lastTUNHealthCheck     time.Time
	tunNetworkFingerprint  string
	runtimeAdapters        func() ([]AdapterView, error)
	runtimeBindings        []AdapterView
	runtimeBindingMode     string
	runtimeBindingNotice   string
	runtimeBindingCancel   context.CancelFunc
	recoveryIntent         uint64
	compatCancel           context.CancelFunc
	runtimeBindingRefresh  bool
	runtimeBindingEnabled  bool
	runtimeBindingRecovery *runtimeBindingRecovery
	runtimeBindingRestarts []time.Time
	bindingMonitorDone     chan struct{}
	tunConnectivityNotice  string
	ipv4OnlyFallback       bool
	blockedDomains         *BlockedDomainService
	dnsFallbackApplied     bool
	wfpFallbackApplied     bool
	compatRestarting       bool
	compatibilityNotice    string
	coreFailure            string
	proxyRecoveryNotice    string
	proxyRecoveryError     string
	hostElevated           bool
	elevatedProxySafe      bool
	hostPrivilegeDetail    string
	clashAPI               clashAPIConfig
	tunAggregationEndpoint string
	tunDNSBootstrap        dnsResolveResult
	tunDefaultOutbound     string
	closing                bool
}

type dnsFallbackEvent struct {
	Adapter string `json:"adapter"`
	Policy  string `json:"policy"`
	Reason  string `json:"reason"`
}

type coreLogEvent struct {
	Component string `json:"component"`
	Message   string `json:"message"`
}

func shouldTakeOverSystemProxy(mode string, settings AppSettings) bool {
	return mode == "proxy" && settings.SystemProxyTakeover
}

func NewEngineService(settings *SettingsService, adapters *AdapterService, logs ...*SupportLogStore) *EngineService {
	return newEngineService(settings, adapters, nil, HostPrivilegeCompatibility{}, logs...)
}

func NewEngineServiceWithDomains(
	settings *SettingsService,
	adapters *AdapterService,
	blockedDomains *BlockedDomainService,
	logs ...*SupportLogStore,
) *EngineService {
	return newEngineService(settings, adapters, blockedDomains, HostPrivilegeCompatibility{}, logs...)
}

func NewEngineServiceWithDomainsAndHostPrivilege(
	settings *SettingsService,
	adapters *AdapterService,
	blockedDomains *BlockedDomainService,
	hostPrivilege HostPrivilegeCompatibility,
	logs ...*SupportLogStore,
) *EngineService {
	return newEngineService(settings, adapters, blockedDomains, hostPrivilege, logs...)
}

func newEngineService(
	settings *SettingsService,
	adapters *AdapterService,
	blockedDomains *BlockedDomainService,
	hostPrivilege HostPrivilegeCompatibility,
	logs ...*SupportLogStore,
) *EngineService {
	var recoveryNotice string
	var recoveryErr error
	if !hostPrivilege.Elevated || hostPrivilege.ProxySafe {
		recoveryNotice, recoveryErr = restoreSystemProxyDetailed()
	}
	var supportLogs *SupportLogStore
	if len(logs) > 0 {
		supportLogs = logs[0]
	}
	service := &EngineService{
		client: engineclient.New(), settings: settings, adapters: adapters,
		logs: supportLogs, tun: NewTunService(settings, adapters),
		blockedDomains: blockedDomains, lifecycleGate: make(chan struct{}, 1),
		proxyRecoveryNotice: recoveryNotice,
		hostElevated:        hostPrivilege.Elevated,
		elevatedProxySafe:   hostPrivilege.ProxySafe,
		hostPrivilegeDetail: strings.TrimSpace(hostPrivilege.Detail),
	}
	if blockedDomains != nil {
		blockedDomains.evictRuntime = service.evictDomainQuarantines
	}
	if recoveryErr != nil {
		service.proxyRecoveryError = recoveryErr.Error()
	}
	if supportLogs != nil {
		if hostPrivilege.Elevated {
			supportLogs.RecordEvent("host_privilege", "compatibility_mode", map[string]any{
				"proxy_safe": hostPrivilege.ProxySafe,
				"detail":     strings.TrimSpace(hostPrivilege.Detail),
			})
		}
		if service.proxyRecoveryError != "" {
			supportLogs.RecordEvent("system_proxy", "startup_recovery_failed", map[string]any{"message": service.proxyRecoveryError})
		} else if service.proxyRecoveryNotice != "" {
			supportLogs.RecordEvent("system_proxy", "startup_recovery_notice", map[string]any{"message": service.proxyRecoveryNotice})
		}
	}
	adapters.saveRuntimeSelection = service.saveRuntimeSelection
	service.bindingMonitorDone = make(chan struct{})
	go service.consumeCoreEvents()
	go service.watchRuntimeBindings()
	return service
}

// PreflightService is shared by explicit checks and the actual start.
func (s *EngineService) PreflightService() *TunService { return s.tun }

func (s *EngineService) consumeCoreEvents() {
	events := s.client.Events()
	done := s.client.Done()
	for {
		var event engineclient.Event
		select {
		case <-s.client.Disconnected():
			s.reconcileCoreLoss()
			continue
		case event = <-events:
		case event = <-s.client.Logs():
		case <-done:
			return
		}
		if !s.client.Current(event) {
			continue
		}
		switch event.Name {
		case "dns.fallback_required":
			var fallback dnsFallbackEvent
			if json.Unmarshal(event.Data, &fallback) == nil {
				s.handleDNSFallback(fallback)
			}
		case "tun.state_changed":
			var status tunStatus
			if json.Unmarshal(event.Data, &status) == nil &&
				status.State == "failed" && isWFPCompatibilityError(status.LastError) {
				s.handleWFPCompatibility(status)
			}
		case "log.record":
			var record coreLogEvent
			if s.logs != nil && json.Unmarshal(event.Data, &record) == nil {
				s.logs.Record("[Core/"+record.Component+"] "+record.Message, false)
			}
		}
	}
}

// A compatibility restart holds the same execution right as a rebind. It
// cannot re-enable a session after the user's stop has revoked its intent.
func (s *EngineService) recoverCompatibility(intent uint64) (error, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	s.mu.Lock()
	if intent != s.recoveryIntent || !s.runtimeBindingEnabled || s.closing {
		s.mu.Unlock()
		return context.Canceled, nil
	}
	s.compatCancel = cancel
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.compatCancel = nil; s.mu.Unlock() }()
	if err := s.acquireLifecycle(ctx); err != nil {
		return err, nil
	}
	defer s.releaseLifecycle()
	if err := ctx.Err(); err != nil {
		return err, nil
	}
	if _, err := s.stopLocked(ctx); err != nil {
		return err, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, err := s.startLocked(ctx, "tun")
	return nil, err
}

func (s *EngineService) handleDNSFallback(event dnsFallbackEvent) {
	s.mu.Lock()
	settings := s.settings.Get()
	if s.closing || !s.runtimeBindingEnabled || settings.Mode != "tun" || settings.DNSPolicy == "custom" || event.Policy == "custom" || settings.DNSPolicy == "dot" || event.Policy == "dot" || s.dnsFallbackApplied || s.compatRestarting {
		s.mu.Unlock()
		return
	}
	s.dnsFallbackApplied = true
	s.compatRestarting = true
	intent := s.recoveryIntent
	s.compatibilityNotice = ""
	if s.logs != nil {
		s.logs.RecordEvent("dns_compatibility", "restart_requested", map[string]any{
			"adapter": event.Adapter, "policy": event.Policy, "reason": event.Reason,
		})
	}
	s.mu.Unlock()

	stopErr, startErr := s.recoverCompatibility(intent)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.compatRestarting = false
	if s.recoveryIntent != intent {
		return
	}
	if stopErr != nil || startErr != nil {
		s.compatibilityNotice = "提示：DoH 兼容模式重启失败，聚合已停止；请检查日志后重试"
		if s.logs != nil {
			s.logs.RecordEvent("dns_compatibility", "restart_failed", map[string]any{
				"stop_error": errorText(stopErr), "start_error": errorText(startErr),
			})
		}
		return
	}
	s.compatibilityNotice = "提示：检测到当前网络的 DoH 不兼容，已自动切换传统 DNS 并完成一次受控重启"
	if s.logs != nil {
		s.logs.RecordEvent("dns_compatibility", "restart_completed", map[string]any{
			"adapter": event.Adapter, "previous_policy": event.Policy,
		})
	}
}

func (s *EngineService) handleWFPCompatibility(status tunStatus) {
	s.mu.Lock()
	settings := s.settings.Get()
	if s.closing || !s.runtimeBindingEnabled || settings.Mode != "tun" || !settings.StrictRoute ||
		s.wfpFallbackApplied || s.compatRestarting {
		s.mu.Unlock()
		return
	}
	s.wfpFallbackApplied = true
	s.compatRestarting = true
	intent := s.recoveryIntent
	s.compatibilityNotice = ""
	_ = s.settings.RememberWFPCompatibilityFailure(status.LastError)
	if s.logs != nil {
		s.logs.RecordEvent("wfp_compatibility", "restart_requested", map[string]any{
			"reason": status.LastError,
		})
	}
	s.mu.Unlock()

	stopErr, startErr := s.recoverCompatibility(intent)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.compatRestarting = false
	if s.recoveryIntent != intent {
		return
	}
	if stopErr != nil || startErr != nil {
		s.compatibilityNotice = "提示：WFP 兼容模式重启失败，聚合已停止；请检查日志后重试"
		if s.logs != nil {
			s.logs.RecordEvent("wfp_compatibility", "restart_failed", map[string]any{
				"stop_error": errorText(stopErr), "start_error": errorText(startErr),
			})
		}
		return
	}
	s.compatibilityNotice = "提示：检测到当前设备的 WFP 严格路由不兼容，本次已降级兼容 TUN 并完成一次受控重启"
	if s.logs != nil {
		s.logs.RecordEvent("wfp_compatibility", "restart_completed", map[string]any{
			"reason": status.LastError,
		})
	}
}

func isWFPCompatibilityError(message string) bool {
	value := strings.ToLower(message)
	for _, marker := range []string{
		"wfp", "bfe", "fwpm", "filtering platform", "strict route", "dns leak",
	} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func (s *EngineService) Snapshot() (EngineSnapshot, error) {
	// An idle Agent has no Core, but a terminal transport is not an idle Agent.
	select {
	case <-s.client.Done():
		return EngineSnapshot{}, errors.New("聚合核心连接已关闭")
	default:
	}
	if phase := s.currentTransition(); phase != "" {
		settings := s.settings.Cached()
		return EngineSnapshot{
			Phase: phase, Mode: settings.Mode, Weighted: settings.Weighted, Strategy: effectiveSchedulingStrategy(settings),
			CoreConnected: s.client.Hello().ProtocolVersion != 0, SampledAt: time.Now(),
		}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	hello := s.client.Hello()
	if hello.ProtocolVersion == 0 {
		settings := s.settings.Cached()
		s.mu.Lock()
		reason := s.proxyRecoveryNotice
		if s.proxyRecoveryError != "" {
			reason = "系统代理恢复失败：" + s.proxyRecoveryError
		}
		failure := s.coreFailure
		wasActive := s.runtimeBindingEnabled
		s.mu.Unlock()
		if wasActive {
			return EngineSnapshot{}, errors.New("聚合核心失去连接，正在核对网络状态")
		}
		phase := "stopped"
		if failure != "" {
			phase = "failed"
			reason = failure
		}
		return EngineSnapshot{Phase: phase, Mode: settings.Mode, Strategy: effectiveSchedulingStrategy(settings), Weighted: settings.Weighted, Reason: reason, SampledAt: time.Now()}, nil
	}
	var quarantineToken uint64
	if s.blockedDomains != nil {
		quarantineToken = s.blockedDomains.runtimeSampleToken()
	}
	var status engineStatusResult
	if err := s.client.Request(ctx, "engine.status", nil, &status); err != nil {
		return EngineSnapshot{}, fmt.Errorf("读取聚合核心状态失败：%w", err)
	}
	settings := s.settings.Cached()
	snapshot := EngineSnapshot{
		Phase: status.Engine.State, Mode: settings.Mode, Weighted: settings.Weighted, Strategy: effectiveSchedulingStrategy(settings), Reason: status.Engine.Reason,
		CoreConnected: true, CoreVersion: hello.EngineVersion, CoreElevated: hello.Elevated,
		SampledAt: time.Now(),
	}
	s.mu.Lock()
	if s.compatibilityNotice != "" {
		snapshot.Reason = s.compatibilityNotice
	} else if s.runtimeBindingNotice != "" {
		snapshot.Reason = s.runtimeBindingNotice
	} else if s.tunConnectivityNotice != "" && status.Engine.State == "running" {
		snapshot.Reason = s.tunConnectivityNotice
	} else if s.proxyRecoveryError != "" {
		snapshot.Reason = "提示：系统代理恢复失败：" + s.proxyRecoveryError
	} else if s.proxyRecoveryNotice != "" && snapshot.Reason == "" {
		snapshot.Reason = "提示：" + s.proxyRecoveryNotice
	}
	snapshot.IPv4OnlyFallback = s.ipv4OnlyFallback && status.Engine.State == "running"
	snapshot.Reason = withTUNFallbackNotice(snapshot.Reason, snapshot.IPv4OnlyFallback)
	if status.Engine.State != "running" && status.Engine.State != "degraded" {
		s.last = telemetrySample{}
		s.lastCDNLog = time.Time{}
		s.lastPerformanceLog = time.Time{}
		s.mu.Unlock()
		return snapshot, nil
	}
	s.mu.Unlock()
	telemetry, err := sampleTelemetry(ctx, status, s.client.Request)
	if err != nil {
		return EngineSnapshot{}, err
	}
	snapshot.StartedAt = telemetry.StartedAt
	s.mu.Lock()
	logCDN := s.logs != nil && telemetry.SteamCDN.Enabled && time.Since(s.lastCDNLog) >= 10*time.Second
	if logCDN {
		s.lastCDNLog = time.Now()
	}
	s.mu.Unlock()
	if logCDN {
		telemetry.SteamCDN.CoreVersion, telemetry.SteamCDN.CoreCommit = hello.EngineVersion, hello.Commit
		telemetry.SteamCDN.ConfiguredMode = settings.Mode
		telemetry.SteamCDN.Available = slices.Contains(hello.Capabilities, "steam_cdn.configure")
		s.logs.RecordEvent("steam_cdn", "runtime", map[string]any{"status": telemetry.SteamCDN})
	}
	snapshot.SampledAt = telemetry.SampledAt
	snapshot.TCPProfile = telemetry.TCPProfile
	if telemetry.Scheduling.Strategy != "" {
		snapshot.Strategy = telemetry.Scheduling.Strategy
		snapshot.Weighted = snapshot.Strategy == "weighted"
	}
	snapshot.Connections = telemetry.Total.Connections
	snapshot.SessionBytes = telemetry.Total.BytesDown + telemetry.Total.BytesUp
	s.mu.Lock()
	s.last.update(telemetry)
	snapshot.DownloadBPS = s.last.downloadBPS
	snapshot.UploadBPS = s.last.uploadBPS
	for _, item := range telemetry.Adapters {
		id := item.Name
		for _, binding := range s.runtimeBindings {
			if binding.Name == item.Name {
				id = binding.ID
				break
			}
		}
		runtime := AdapterRuntime{
			ID: id, Connections: item.Connections, BytesDown: item.BytesDown,
			BytesUp: item.BytesUp, HealthState: item.HealthState, IPv4Health: item.IPv4Health, IPv6Health: item.IPv6Health,
		}
		rates := s.last.adapterRates[item.Name]
		runtime.DownloadBPS, runtime.UploadBPS = rates[0], rates[1]
		snapshot.Adapters = append(snapshot.Adapters, runtime)
	}
	performanceNow := time.Now()
	shouldLogPerformance := shouldRecordPerformance(
		performanceNow,
		s.lastPerformanceLog,
		snapshot.DownloadBPS,
		snapshot.UploadBPS,
	)
	if shouldLogPerformance {
		s.lastPerformanceLog = performanceNow
	}
	s.mu.Unlock()
	if shouldLogPerformance && s.logs != nil {
		adapters := make([]map[string]any, 0, len(snapshot.Adapters))
		for _, adapter := range snapshot.Adapters {
			adapters = append(adapters, map[string]any{
				"name": adapter.ID, "download_bps": adapter.DownloadBPS,
				"upload_bps": adapter.UploadBPS, "connections": adapter.Connections,
				"health": adapter.HealthState,
			})
		}
		s.logs.RecordEvent("performance", "throughput_sample", map[string]any{
			"rate_unit": "bytes_per_second", "strategy": snapshot.Strategy,
			"sampled_at": snapshot.SampledAt, "hotspot": hotspotPerformanceFields(s.HotspotStatus()),
			"tcp_profile": telemetry.TCPProfile, "download_bps": snapshot.DownloadBPS,
			"udp_profile": telemetry.UDPProfile, "udp_strategy": telemetry.Scheduling.UDPStrategy,
			"udp_state": telemetry.Scheduling.UDPState, "effective_tcp_strategy": telemetry.Scheduling.EffectiveTCPStrategy,
			"upload_bps": snapshot.UploadBPS, "connections": snapshot.Connections,
			"adapters": adapters,
		})
	}
	if s.blockedDomains != nil && settings.BlockedDomainBypass {
		syncDomainQuarantines(ctx, s.client.Request, s.blockedDomains, hello.Capabilities, settings.BlockedDomainExpiry, quarantineToken, telemetry)
	}
	return snapshot, nil
}

// CheckConnectivity runs on the Agent's slower schedule, never in a snapshot
// handler. Discard probes when stop or reassignment retired the endpoint.
func (s *EngineService) CheckConnectivity(ctx context.Context) {
	settings := s.settings.Cached()
	shouldCheckTUN := false
	s.mu.Lock()
	if s.runtimeBindingEnabled && s.tunAggregationEndpoint != "" && settings.Mode == "tun" && !settings.ForceTUNBypass && time.Since(s.lastTUNHealthCheck) >= 30*time.Second {
		s.lastTUNHealthCheck = time.Now()
		shouldCheckTUN = true
	}
	s.mu.Unlock()
	if shouldCheckTUN {
		s.recordTUNNetworkEnvironment(false)
		probeContext, cancel := context.WithTimeout(ctx, 12*time.Second)
		s.mu.Lock()
		aggregationEndpoint := s.tunAggregationEndpoint
		dnsBootstrap := s.tunDNSBootstrap
		defaultOutbound := s.tunDefaultOutbound
		s.mu.Unlock()
		var tunReport tunConnectivityReport
		var tunErr error
		if aggregationEndpoint != "" {
			tunReport, tunErr = probeTUNConnectivityThroughChannels(probeContext, aggregationEndpoint, dnsBootstrap, s.resolveConnectivityDNS)
			tunReport, tunErr = discountRejectedTUNDataPath(tunReport, tunErr, defaultOutbound)
		} else {
			tunErr = errors.New("aggregation channel endpoint is unavailable")
			tunReport = tunConnectivityReport{Checks: []tunConnectivityCheck{{
				Stage: "aggregation_data", Endpoint: "aggregation-channel", Outbound: "aggregation", Error: tunErr.Error(),
			}}}
		}
		s.mu.Lock()
		active := s.runtimeBindingEnabled && s.tunAggregationEndpoint == aggregationEndpoint && s.transitionPhase == ""
		s.mu.Unlock()
		if !active || ctx.Err() != nil {
			cancel()
			return
		}
		if s.logs != nil && len(tunReport.Checks) > 0 {
			s.logs.RecordEvent("tun_connectivity", "watchdog_check", map[string]any{
				"checks": tunReport.Checks, "error": errorText(tunErr),
			})
		}
		cancel()
		// Public endpoints and adapter-bound probes can be blocked independently
		// of user traffic. They are diagnostic evidence, never a stop command.
		s.recordTUNConnectivityOutcome(tunErr)
	}
}

func sampleTelemetry(ctx context.Context, status engineStatusResult, request func(context.Context, string, any, any) error) (telemetryResult, error) {
	if status.Proxy != nil && status.Proxy.Telemetry != nil {
		return *status.Proxy.Telemetry, nil
	}
	var telemetry telemetryResult
	if err := request(ctx, "engine.telemetry", map[string]any{"include_connections": false}, &telemetry); err != nil {
		return telemetryResult{}, fmt.Errorf("读取聚合遥测失败：%w", err)
	}
	return telemetry, nil
}

// RepairWFP is an explicit settings action. It never elevates the WebView2
// host: the installed service is preferred, with the authenticated runas Core
// retained as the development fallback.
func (s *EngineService) RepairWFP() (WFPRepairResult, error) {
	lifecycleCtx, lifecycleCancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer lifecycleCancel()
	if err := s.acquireLifecycle(lifecycleCtx); err != nil {
		return WFPRepairResult{}, err
	}
	defer s.releaseLifecycle()
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return WFPRepairResult{}, errors.New("HypoMux 正在退出")
	}
	s.mu.Unlock()
	if hello := s.client.Hello(); hello.ProtocolVersion != 0 {
		var status engineStatusResult
		statusCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		statusErr := s.client.Request(statusCtx, "engine.status", nil, &status)
		cancel()
		if statusErr == nil && status.Engine.State != "stopped" && status.Engine.State != "failed" {
			return WFPRepairResult{}, errors.New("请先停止聚合，再修复 WFP/BFE 组件")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	hello, err := s.client.EnsureElevated(ctx)
	if err != nil {
		return WFPRepairResult{}, err
	}
	if !hello.Elevated {
		return WFPRepairResult{}, errors.New("独立聚合核心未获得管理员权限")
	}
	var result WFPRepairResult
	if err := s.client.Request(ctx, "wfp.inspect", map[string]any{"repair": true}, &result); err != nil {
		_ = s.settings.RememberWFPCompatibilityFailure(err.Error())
		return result, fmt.Errorf("WFP/BFE 修复失败：%w", err)
	}
	if result.EngineReady {
		_ = s.settings.ClearWFPCompatibilityFailure()
	} else {
		_ = s.settings.RememberWFPCompatibilityFailure(result.Detail)
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	s.client.Shutdown(shutdownCtx)
	shutdownCancel()
	return result, nil
}

func shouldRecordPerformance(
	now time.Time,
	last time.Time,
	downloadBPS float64,
	uploadBPS float64,
) bool {
	const minimumThroughput = 10 * 1024 * 1024
	if downloadBPS+uploadBPS < minimumThroughput {
		return false
	}
	return last.IsZero() || now.Sub(last) >= 5*time.Second
}

func (s *EngineService) recordStartStage(stage string, fields map[string]any) {
	if s.logs != nil {
		s.logs.RecordEvent("engine_start", stage, fields)
	}
}

func (s *EngineService) acquireLifecycle(ctx context.Context) error {
	select {
	case s.lifecycleGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("等待 Core 生命周期操作超时：%w", ctx.Err())
	}
}

func (s *EngineService) releaseLifecycle() {
	<-s.lifecycleGate
}

func (s *EngineService) currentTransition() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.transitionPhase
}

func (s *EngineService) clearTransition(expected string) {
	s.mu.Lock()
	if s.transitionPhase == expected {
		s.transitionPhase = ""
	}
	s.mu.Unlock()
}

func (s *EngineService) Stop() (EngineSnapshot, error) {
	s.cancelRuntimeBindingRefresh()
	s.cancelHotspotStart()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return EngineSnapshot{}, err
	}
	defer s.releaseLifecycle()
	return s.stopLocked(ctx)
}

func (s *EngineService) stopLocked(ctx context.Context) (EngineSnapshot, error) {
	s.mu.Lock()
	s.coreFailure = ""
	s.transitionPhase = "stopping"
	s.mu.Unlock()
	defer s.clearTransition("stopping")
	// Release hotspot sharing while its TUN connection profile still exists.
	hotspotCtx, hotspotCancel := context.WithTimeout(ctx, 45*time.Second)
	hotspotErr := s.stopHotspot(hotspotCtx)
	hotspotCancel()
	if s.logs != nil {
		s.logs.RecordEvent("engine", "stop_requested", nil)
	}
	hello := s.client.Hello()
	connected := hello.ProtocolVersion != 0
	// Restore the owned proxy before closing its listener. Never launch
	// another Core merely to stop an idle or already lost session.
	var request requestCore
	if connected {
		if slices.Contains(hello.Capabilities, "steam_cdn.configure") && s.logs != nil {
			var status SteamCDNStatus
			if err := s.client.Request(ctx, "steam_cdn.configure", map[string]any{}, &status); err == nil {
				status.CoreVersion, status.CoreCommit = hello.EngineVersion, hello.Commit
				status.ConfiguredMode, status.Available = s.settings.Get().Mode, true
				s.logs.RecordEvent("steam_cdn", "before_stop", map[string]any{"status": status})
			}
		}
		request = s.client.Request
	}
	firstError := releaseNetwork(ctx, request, true, s.restoreOwnedProxy)
	s.mu.Lock()
	s.last = telemetrySample{}
	s.lastCDNLog = time.Time{}
	s.lastPerformanceLog = time.Time{}
	s.clearTUNResourcesLocked()
	// An automatic restart owns a recovery intent until startup succeeds.
	// Keep it across cleanup/start failures; explicit Stop cancels it first.
	if s.runtimeBindingRecovery == nil || !s.runtimeBindingEnabled {
		s.runtimeBindings = nil
		s.runtimeBindingMode = ""
		s.runtimeBindingEnabled = false
		s.runtimeBindingRecovery = nil
		s.runtimeBindingNotice = ""
	}
	if !s.compatRestarting && !s.runtimeBindingRefresh {
		s.dnsFallbackApplied = false
		s.wfpFallbackApplied = false
		s.compatibilityNotice = ""
	}
	s.mu.Unlock()

	cfg := s.settings.Cached()
	snapshot := EngineSnapshot{
		Phase: "stopped", Mode: cfg.Mode, Weighted: cfg.Weighted, Strategy: effectiveSchedulingStrategy(cfg), CoreConnected: connected,
		CoreVersion: hello.EngineVersion, CoreElevated: hello.Elevated, SampledAt: time.Now(),
	}
	if s.logs != nil {
		fields := map[string]any{}
		reason := "stopped"
		if firstError != nil {
			fields["message"] = firstError.Error()
			reason = "stop_error"
		}
		s.logs.RecordEvent("engine", reason, fields)
		s.logs.Finish(reason)
	}
	return snapshot, errors.Join(firstError, hotspotErr)
}

func (s *EngineService) Shutdown() { _ = s.Close() }

func (s *EngineService) Close() error {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	_, stopErr := s.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.client.Shutdown(ctx)
	s.client.Close()
	if s.bindingMonitorDone != nil {
		<-s.bindingMonitorDone
	}
	return stopErr
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func engineAdapters(adapters []AdapterView) []map[string]any {
	result := make([]map[string]any, 0, len(adapters))
	for _, adapter := range adapters {
		result = append(result, map[string]any{
			"name": adapter.Name, "source_ip": adapter.Address, "if_index": adapter.IfIndex,
			"source_ipv6": adapter.SourceIPv6, "ipv6_if_index": adapter.IPv6IfIndex,
			"weight": adapter.Weight, "dns_servers": adapter.DNSServers,
		})
	}
	return result
}

func selectedAdaptersHaveIPv6(adapters []AdapterView) bool {
	for _, adapter := range adapters {
		if strings.TrimSpace(adapter.SourceIPv6) != "" {
			return true
		}
	}
	return false
}

func selectedAdaptersHaveIPv4(adapters []AdapterView) bool {
	for _, adapter := range adapters {
		if strings.TrimSpace(adapter.Address) != "" {
			return true
		}
	}
	return false
}

func max64(a int64, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
