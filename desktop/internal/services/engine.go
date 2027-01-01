package services

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/hotspot"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/steamregion"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/systemproxy"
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
	CleanupPending bool       `json:"cleanup_pending,omitempty"`
	Tun            *tunStatus `json:"tun,omitempty"`
	Proxy          *struct {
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
	StartedAt time.Time       `json:"started_at"`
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
	GameUDP        *observe.GameActivity `json:"game_udp,omitempty"`
	Quota          string                `json:"quota,omitempty"`
	Name           string                `json:"name"`
	Connections    int                   `json:"connections"`
	BytesUp        int64                 `json:"bytes_up"`
	BytesDown      int64                 `json:"bytes_down"`
	HealthState    string                `json:"health_state"`
	CooldownUntil  *time.Time            `json:"cooldown_until,omitempty"`
	IPv4Health     FamilyRuntimeHealth   `json:"ipv4_health,omitempty"`
	IPv6Health     FamilyRuntimeHealth   `json:"ipv6_health,omitempty"`
	HealthFails    int64                 `json:"health_failures"`
	HealthOK       int64                 `json:"health_successes"`
	LastPoolFlowAt *time.Time            `json:"last_pool_flow_at,omitempty"`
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
	HealthChanges []pathChange `json:"health_changes"`
	Scheduling    struct {
		GameMode  bool              `json:"game_mode,omitempty"`
		State     string            `json:"state"`
		Decisions map[string]uint64 `json:"decisions"`
		Links     []struct {
			Name string `json:"name"`
			observe.LinkScheduling
		} `json:"links"`
		Strategy             string `json:"strategy"`
		EffectiveTCPStrategy string `json:"effective_tcp_strategy"`
		UDPStrategy          string `json:"udp_strategy"`
		UDPState             string `json:"udp_state"`
	} `json:"scheduling"`
	SteamCDN              SteamCDNStatus        `json:"steam_cdn"`
	StartedAt             time.Time             `json:"started_at"`
	SampledAt             time.Time             `json:"sampled_at"`
	TCPProfile            string                `json:"tcp_profile,omitempty"`
	UDPProfile            string                `json:"udp_profile,omitempty"`
	Adapters              []adapterTelemetry    `json:"adapters"`
	Connections           []connectionTelemetry `json:"active_connections"`
	DomainQuarantines     []BlockedDomainEntry  `json:"domain_quarantines"`
	DomainIsolationExpiry *bool                 `json:"domain_isolation_expiry"`
	Total                 struct {
		Connections int   `json:"connections"`
		BytesUp     int64 `json:"bytes_up"`
		BytesDown   int64 `json:"bytes_down"`
	} `json:"total"`
}

type AdapterRuntime = observe.AdapterRuntime

type FamilyRuntimeHealth = observe.FamilyRuntimeHealth

type EngineSnapshot = observe.EngineSnapshot

type ProxySession = observe.ProxySession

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

type EngineService struct {
	usage                  usageBook
	rules                  *rulepublish.Publisher
	hotspot                *hotspotSession
	hotspotLifecycle       hotspot.Lifecycle
	mu                     sync.Mutex
	lifecycleGate          chan struct{}
	preflightCancel        context.CancelFunc
	changeScanCancel       context.CancelFunc
	transitionPhase        string
	runtimeGeneration      uint64
	runtimeSession         string
	client                 *engineclient.Client
	settings               *config.Store
	adapters               *AdapterService
	logs                   *SupportLogStore
	tun                    *TunService
	throughput             observe.Throughput
	lastCDNLog             time.Time
	steamRegions           steamregion.Reader
	regionSynced           time.Time
	regionSession          time.Time
	lastPerformanceLog     time.Time
	healthLog              healthCursor
	activeTUN              tunRuntime
	runtimeAdapters        func() ([]AdapterView, error)
	runtimeBindings        []AdapterView
	runtimePool            []AdapterView
	poolUncertain          bool
	linkRecoveries         map[string]linkRecovery
	runtimeFixedCount      int
	runtimeLocal           config.LocalPolicy
	runtimeBindingMode     string
	runtimeProxy           *ProxySession
	runtimeDomainIsolation bool
	domainSyncFailed       bool // serialized by lifecycleGate
	runtimeBindingNotice   string
	runtimeBindingCancel   context.CancelFunc
	recoveryIntent         uint64
	compatibility          compatibilityRecovery
	runtimeBindingScan     bool
	runtimeBindingRefresh  bool
	runtimeBindingEnabled  bool
	runtimeBindingRecovery *runtimeBindingRecovery
	runtimeBindingRestarts []time.Time
	bindingReview          bindingReview
	bindingMonitorDone     chan struct{}
	blockedDomains         *BlockedDomainService
	recovery               networkRecovery
	hostElevated           bool
	elevatedProxySafe      bool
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

func shouldTakeOverSystemProxy(mode string, settings config.Profile) bool {
	return mode == "proxy" && settings.SystemProxyTakeover
}

func NewEngineService(settings *config.Store, adapters *AdapterService, logs ...*SupportLogStore) *EngineService {
	return newEngineService(settings, adapters, nil, HostPrivilegeCompatibility{}, logs...)
}

func NewEngineServiceWithDomains(
	settings *config.Store,
	adapters *AdapterService,
	blockedDomains *BlockedDomainService,
	logs ...*SupportLogStore,
) *EngineService {
	return newEngineService(settings, adapters, blockedDomains, HostPrivilegeCompatibility{}, logs...)
}

func NewEngineServiceWithDomainsAndHostPrivilege(
	settings *config.Store,
	adapters *AdapterService,
	blockedDomains *BlockedDomainService,
	hostPrivilege HostPrivilegeCompatibility,
	logs ...*SupportLogStore,
) *EngineService {
	return newEngineService(settings, adapters, blockedDomains, hostPrivilege, logs...)
}

func newEngineService(
	settings *config.Store,
	adapters *AdapterService,
	blockedDomains *BlockedDomainService,
	hostPrivilege HostPrivilegeCompatibility,
	logs ...*SupportLogStore,
) *EngineService {
	var recoveryNotice string
	var recoveryErr error
	if !hostPrivilege.Elevated || hostPrivilege.ProxySafe {
		recoveryNotice, recoveryErr = systemproxy.Restore()
	}
	var supportLogs *SupportLogStore
	if len(logs) > 0 {
		supportLogs = logs[0]
	}
	service := &EngineService{
		client: engineclient.New(), settings: settings, adapters: adapters,
		usage: usageBook{path: filepath.Join(filepath.Dir(settings.ConfigPath()), "link-usage.json")},
		rules: rulepublish.New(filepath.Dir(settings.ConfigPath()), nil),
		logs:  supportLogs, tun: NewTunService(settings, adapters),
		blockedDomains: blockedDomains, lifecycleGate: make(chan struct{}, 1),
		recovery:          networkRecovery{notice: recoveryNotice},
		hostElevated:      hostPrivilege.Elevated,
		elevatedProxySafe: hostPrivilege.ProxySafe,
	}
	if blockedDomains != nil {
		blockedDomains.evictRuntime = service.evictDomainQuarantines
	}
	if recoveryErr != nil {
		service.recovery.retryProxyStartup = systemproxy.Restore
		service.recovery.pending = "系统代理恢复失败：" + recoveryErr.Error()
	}
	if supportLogs != nil {
		if hostPrivilege.Elevated {
			supportLogs.RecordEvent("host_privilege", "compatibility_mode", map[string]any{
				"proxy_safe": hostPrivilege.ProxySafe,
				"detail":     strings.TrimSpace(hostPrivilege.Detail),
			})
		}
		if service.recovery.pending != "" {
			supportLogs.RecordEvent("system_proxy", "startup_recovery_failed", map[string]any{"message": service.recovery.pending})
		} else if service.recovery.notice != "" {
			supportLogs.RecordEvent("system_proxy", "startup_recovery_notice", map[string]any{"message": service.recovery.notice})
		}
	}
	adapters.saveRuntimeSelection = service.saveRuntimeSelection
	service.bindingMonitorDone = make(chan struct{})
	go service.consumeCoreEvents()
	go service.watchRuntimeBindings()
	return service
}

// RulePublisher serializes startup and live rule edits for this profile.
func (s *EngineService) RulePublisher() *rulepublish.Publisher { return s.rules }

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
				s.recoverCompatibility(compatibilityEvent{dns: &fallback})
			}
		case "tun.state_changed":
			var status tunStatus
			if json.Unmarshal(event.Data, &status) == nil && status.State == "failed" {
				s.recoverCompatibility(compatibilityEvent{wfpError: status.LastError})
			}
		case "log.record":
			var record coreLogEvent
			if s.logs != nil && json.Unmarshal(event.Data, &record) == nil {
				s.logs.Record("[Core/"+record.Component+"] "+record.Message, false)
			}
		}
	}
}

func shouldRecordPerformance(
	now time.Time,
	last time.Time,
	downloadBPS float64,
	uploadBPS float64,
	alternatives ...*observe.Rate,
) bool {
	const minimumThroughput = 10 * 1024 * 1024
	if downloadBPS+uploadBPS >= minimumThroughput {
		return last.IsZero() || now.Sub(last) >= 5*time.Second
	}
	// A quiet Core used to suppress the very samples needed to diagnose
	// a direct download. Keep these comparisons infrequent on busy LANs.
	if !last.IsZero() && now.Sub(last) < 30*time.Second {
		return false
	}
	for _, rate := range alternatives {
		if rate != nil && ((downloadBPS < 8*1024 && rate.Download >= 64*1024) ||
			(uploadBPS < 8*1024 && rate.Upload >= 64*1024)) {
			return true
		}
	}
	return false
}

func (s *EngineService) recordStartStage(stage string, fields map[string]any) {
	if s.logs != nil {
		s.logs.RecordEvent("engine_start", stage, fields)
	}
}

func (s *EngineService) Stop() (EngineSnapshot, error) {
	finish := s.hotspotLifecycle.BeginStop()
	defer finish()
	s.cancelRuntimeBindingRefresh()
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return EngineSnapshot{}, err
	}
	defer s.releaseLifecycle()
	return s.stopLocked(ctx)
}

// StopApproved waits for ownership before disturbing recovery or sharing.
// Local emergency Stop retains its ability to cancel a pending startup.
func (s *EngineService) StopApproved(parent context.Context, expected ApprovedPlan) (EngineSnapshot, error) {
	ctx, cancel := context.WithTimeout(parent, 75*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return EngineSnapshot{}, err
	}
	defer s.releaseLifecycle()
	prefs, rev := s.settings.ObserveWithRevisions()
	pin := expected.session
	if pin == nil || !pin.stop || !expected.SessionCurrent(s) ||
		prefs.DisableExternalControl || prefs.DisableCLINetwork || rev.Automation != expected.Automation ||
		!rev.SamePlan(expected.Revisions, prefs.Mode) ||
		(prefs.DisableCLIHotspot && (pin.sharing || pin.restoring)) {
		return EngineSnapshot{}, config.ErrPlanChanged
	}
	finish := s.hotspotLifecycle.BeginStop()
	defer finish()
	s.cancelRuntimeBindingRefresh()
	return s.stopLocked(ctx)
}

func (s *EngineService) stopLocked(ctx context.Context) (EngineSnapshot, error) {
	s.mu.Lock()
	s.recovery.disconnected = ""
	s.beginTransitionLocked("stopping")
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
		s.finalUsage(ctx)
		if slices.Contains(hello.Capabilities, "steam_cdn.configure") && s.logs != nil {
			if status, err := s.steamForLog(ctx); err == nil {
				s.logs.RecordEvent("steam_cdn", "before_stop", map[string]any{"status": status})
			}
		}
		request = s.client.Request
	}
	stopErr := errors.Join(releaseNetwork(ctx, request, true, s.restoreOwnedProxy), hotspotErr)
	s.mu.Lock()
	s.recovery.pending = errorText(stopErr)
	proxyNotice := s.recovery.proxyNotice()
	s.throughput.Reset()
	s.lastCDNLog = time.Time{}
	s.lastPerformanceLog = time.Time{}
	routes := s.clearTUNResourcesLocked()
	s.runtimeProxy = nil
	s.runtimePool = nil
	s.runtimeDomainIsolation = false
	// An automatic restart owns a recovery intent until startup succeeds.
	// Keep it across cleanup/start failures; explicit Stop cancels it first.
	if s.runtimeBindingRecovery == nil || !s.runtimeBindingEnabled {
		s.runtimeBindings = nil
		s.runtimeFixedCount = 0
		s.runtimeBindingMode = ""
		s.runtimeBindingEnabled = false
		s.runtimeBindingRecovery = nil
		s.runtimeBindingNotice = ""
	}
	s.resetCompatibilityLocked()
	s.mu.Unlock()
	routes.close()

	cfg := s.settings.Observation()
	snapshot := EngineSnapshot{
		Phase: "stopped", Mode: cfg.Mode, Weighted: cfg.Weighted, Strategy: cfg.Strategy, CoreConnected: connected, Reason: proxyNotice,
		CoreVersion: hello.EngineVersion, CoreElevated: hello.Elevated, SampledAt: time.Now(),
	}
	if stopErr != nil {
		markCleanupPending(&snapshot, stopErr.Error())
	}
	if s.logs != nil {
		fields := map[string]any{}
		reason := "stopped"
		if stopErr != nil {
			fields["message"] = stopErr.Error()
			reason = "stop_error"
		}
		s.logs.RecordEvent("engine", reason, fields)
		s.logs.Finish(reason)
	}
	return snapshot, stopErr
}

func (s *EngineService) Shutdown() { _ = s.Close() }

func (s *EngineService) Close() error {
	return s.closeEngine(false)
}

// TryClose keeps the Core transport and recovery monitor usable if an
// interactive quit fails. System shutdown uses Close to release all handles.
func (s *EngineService) TryClose() error {
	return s.closeEngine(true)
}

func (s *EngineService) closeEngine(allowRetry bool) error {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	_, stopErr := s.Stop()
	if allowRetry && stopErr != nil {
		s.mu.Lock()
		s.closing = false
		s.mu.Unlock()
		return stopErr
	}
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
