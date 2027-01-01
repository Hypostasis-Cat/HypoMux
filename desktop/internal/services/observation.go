package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

var errStaleRuntimeSample = errors.New("网络会话已切换，丢弃之前的状态")

// Snapshot never reconciles or writes policy. Only the Agent sampling loop
// may submit maintenance work using the facts captured by a fresh sample.
func (s *EngineService) Snapshot() (EngineSnapshot, error) {
	return s.readSnapshot(context.Background(), false)
}

func (s *EngineService) SampleForAgent(ctx context.Context) (EngineSnapshot, error) {
	return s.readSnapshot(ctx, true)
}

func (s *EngineService) readSnapshot(parent context.Context, sample bool) (EngineSnapshot, error) {
	// An idle Agent has no Core, but a terminal transport is not an idle Agent.
	select {
	case <-s.client.Done():
		return EngineSnapshot{}, errors.New("聚合核心连接已关闭")
	default:
	}
	s.mu.Lock()
	phase, binding := s.transitionLocked()
	generation := s.runtimeGeneration
	pending := s.recovery.pending
	s.mu.Unlock()
	if phase != "" {
		settings := s.settings.Observation()
		return EngineSnapshot{
			Phase: phase, BindingRefresh: binding, Mode: settings.Mode, Weighted: settings.Weighted, Strategy: settings.Strategy,
			CoreConnected: s.client.Hello().ProtocolVersion != 0, SampledAt: time.Now(),
		}, nil
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	hello := s.client.Hello()
	if pending != "" {
		return cleanupSnapshot(s.settings.Observation(), hello, pending), nil
	}
	if hello.ProtocolVersion == 0 {
		settings := s.settings.Observation()
		s.mu.Lock()
		if generation != s.runtimeGeneration {
			s.mu.Unlock()
			return EngineSnapshot{}, errStaleRuntimeSample
		}
		reason := s.recovery.proxyNotice()
		failure := s.recovery.disconnected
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
		return EngineSnapshot{Phase: phase, Mode: settings.Mode, Strategy: settings.Strategy, Weighted: settings.Weighted, Reason: reason, SampledAt: time.Now()}, nil
	}
	var quarantineToken uint64
	if sample && s.blockedDomains != nil {
		quarantineToken = s.blockedDomains.runtimeSampleToken()
	}
	var status engineStatusResult
	if err := s.client.Request(ctx, "engine.status", nil, &status); err != nil {
		return EngineSnapshot{}, fmt.Errorf("读取聚合核心状态失败：%w", err)
	}
	settings := s.settings.Observation()
	snapshot := EngineSnapshot{
		Phase: status.Engine.State, Mode: settings.Mode, Weighted: settings.Weighted, Strategy: settings.Strategy, Reason: status.Engine.Reason,
		CoreConnected: true, CoreVersion: hello.EngineVersion, CoreElevated: hello.Elevated,
		SampledAt: time.Now(),
	}
	s.mu.Lock()
	if generation != s.runtimeGeneration {
		s.mu.Unlock()
		return EngineSnapshot{}, errStaleRuntimeSample
	}
	if status.CleanupPending {
		markCleanupPending(&snapshot, status.Engine.Reason)
	} else if s.recovery.protectionNotice != "" {
		snapshot.Reason = s.recovery.protectionNotice
	} else if s.runtimeBindingNotice != "" {
		snapshot.Reason = s.runtimeBindingNotice
	} else if s.compatibility.notice != "" {
		snapshot.Reason = s.compatibility.notice
	} else if s.activeTUN.notice != "" && status.Engine.State == "running" {
		snapshot.Reason = s.activeTUN.notice
	} else if s.recovery.notice != "" && snapshot.Phase == "stopped" {
		snapshot.Reason = s.recovery.proxyNotice()
	}
	snapshot.IPv4OnlyFallback = s.activeTUN.ipv4OnlyFallback && status.Engine.State == "running"
	snapshot.Reason = withTUNFallbackNotice(snapshot.Reason, snapshot.IPv4OnlyFallback)
	s.activeTUN.routes.observe(&snapshot, status, sample)
	if snapshot.Phase != "running" && snapshot.Phase != "degraded" {
		s.throughput.Reset()
		s.lastCDNLog = time.Time{}
		s.lastPerformanceLog = time.Time{}
		s.mu.Unlock()
		return snapshot, nil
	}
	if s.runtimeBindingMode != "" {
		snapshot.Mode = s.runtimeBindingMode
	}
	snapshot.SessionID = s.runtimeSession
	if snapshot.Mode == "proxy" && s.runtimeProxy != nil {
		active := *s.runtimeProxy
		snapshot.ActiveProxy = &active
	}
	if snapshot.Mode == "tun" {
		snapshot.TUNConnectivity = s.activeTUN.connectivityState()
	}
	s.mu.Unlock()
	telemetry, err := sampleTelemetry(ctx, status, s.client.Request)
	if err != nil {
		return EngineSnapshot{}, err
	}
	snapshot.StartedAt = telemetry.StartedAt
	s.mu.Lock()
	if generation != s.runtimeGeneration {
		s.mu.Unlock()
		return EngineSnapshot{}, errStaleRuntimeSample
	}
	logCDN := sample && s.logs != nil && telemetry.SteamCDN.Enabled && time.Since(s.lastCDNLog) >= 10*time.Second
	if logCDN {
		s.lastCDNLog = time.Now()
	}
	// The acknowledged pool is replaced, never mutated. It excludes retired
	// links and the extra DNS / routing bindings retained by the Core.
	pool := s.runtimePool
	s.mu.Unlock()
	var nic map[string]observe.NICCounters
	var nicAt time.Time
	if sample && len(pool) > 0 {
		nic = make(map[string]observe.NICCounters, len(pool))
		for _, adapter := range pool {
			nic[adapter.ID] = readNICCounters(adapter)
		}
		nicAt = time.Now()
	}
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
		snapshot.SchedulingState = telemetry.Scheduling.State
		snapshot.EffectiveTCPStrategy = telemetry.Scheduling.EffectiveTCPStrategy
		snapshot.EffectiveUDPStrategy = telemetry.Scheduling.UDPStrategy
		snapshot.GameMode = telemetry.Scheduling.GameMode
		snapshot.ElasticAlternatives = telemetry.Scheduling.Decisions["elastic-alternative"]
		snapshot.Weighted = snapshot.Strategy == "weighted"
	}
	snapshot.Connections = telemetry.Total.Connections
	snapshot.SessionBytes = telemetry.Total.BytesDown + telemetry.Total.BytesUp
	s.mu.Lock()
	if generation != s.runtimeGeneration {
		s.mu.Unlock()
		return EngineSnapshot{}, errStaleRuntimeSample
	}
	bindingIDs := make(map[string]string, len(s.runtimeBindings))
	type linkMetadata struct {
		kind   string
		weight int
		member bool
	}
	metadata := make(map[string]linkMetadata, len(s.runtimeBindings))
	for _, binding := range s.runtimeBindings {
		bindingIDs[binding.Name] = binding.ID
		metadata[binding.ID] = linkMetadata{kind: binding.Kind, weight: binding.Weight}
	}
	for _, adapter := range pool {
		metadata[adapter.ID] = linkMetadata{kind: adapter.Kind, weight: adapter.Weight, member: true}
	}
	snapshot.Adapters = make([]AdapterRuntime, 0, len(telemetry.Adapters))
	snapshot.LinkRecoveries = s.linkRecoverySnapshotLocked(telemetry, pool)
	for _, item := range telemetry.Adapters {
		id := bindingIDs[item.Name]
		if id == "" {
			id = item.Name
		}
		meta := metadata[id]
		runtime := AdapterRuntime{
			Kind: meta.kind, Weight: meta.weight, PoolMember: meta.member,
			GameUDP: item.GameUDP,
			ID:      id, Quota: item.Quota, Connections: item.Connections, BytesDown: item.BytesDown,
			BytesUp: item.BytesUp, HealthState: item.HealthState, CooldownUntil: item.CooldownUntil, IPv4Health: item.IPv4Health, IPv6Health: item.IPv6Health,
		}
		for i := range telemetry.Scheduling.Links {
			scheduled := &telemetry.Scheduling.Links[i]
			if scheduled.Name == item.Name {
				runtime.Scheduling = &scheduled.LinkScheduling
				break
			}
		}
		snapshot.Adapters = append(snapshot.Adapters, runtime)
	}
	s.throughput.Update(&snapshot, telemetry.Total.BytesDown, telemetry.Total.BytesUp)
	if sample {
		snapshot.NIC = s.throughput.UpdateNIC(nicAt, nic)
		if snapshot.Mode == "tun" {
			snapshot.TUN = s.activeTUN.traffic.current(time.Now())
		}
	}
	performanceNow := time.Now()
	var nicTotal *observe.Rate
	if snapshot.NIC != nil {
		nicTotal = snapshot.NIC.Total
	}
	shouldLogPerformance := sample && shouldRecordPerformance(
		performanceNow,
		s.lastPerformanceLog,
		snapshot.DownloadBPS,
		snapshot.UploadBPS,
		snapshot.TUN, nicTotal,
	)
	if shouldLogPerformance {
		s.lastPerformanceLog = performanceNow
	}
	var healthEvents []map[string]any
	if sample && s.logs != nil {
		healthEvents = s.healthLog.collect(telemetry, snapshot.Adapters)
	}
	s.mu.Unlock()
	for _, event := range healthEvents {
		s.logs.RecordEvent("network_health", "admission_changed", event)
	}
	if sample {
		if settings.SteamCDNEnabled {
			s.syncSteamRegion(ctx, generation, telemetry.SteamCDN)
		}
		if err := s.meterRuntime(telemetry.StartedAt, snapshot.Adapters, false); err != nil {
			snapshot.Reason = "用量记录不可用，请检查设置目录"
		} else if hello.LocalPolicy {
			if err := s.syncQuota(ctx, bindingIDs, telemetry); err != nil {
				snapshot.Reason = "用量上限尚未同步到聚合核心，正在重试"
			}
		}
	}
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
			"mode": snapshot.Mode, "tun": snapshot.TUN, "nic_total": nicTotal,
			"sampled_at": snapshot.SampledAt, "hotspot": hotspotPerformanceFields(s.HotspotStatus()),
			"tcp_profile": telemetry.TCPProfile, "download_bps": snapshot.DownloadBPS,
			"udp_profile": telemetry.UDPProfile, "udp_strategy": telemetry.Scheduling.UDPStrategy,
			"udp_state": telemetry.Scheduling.UDPState, "effective_tcp_strategy": telemetry.Scheduling.EffectiveTCPStrategy,
			"upload_bps": snapshot.UploadBPS, "connections": snapshot.Connections,
			"adapters": adapters,
		})
	}
	if sample && s.blockedDomains != nil && settings.BlockedDomainBypass {
		if err := s.reconcileQuarantines(ctx, generation, quarantineToken, hello.Capabilities, telemetry); err != nil && snapshot.Reason == "" {
			// Policy persistence is retried on the next sample. The traffic
			// counters above remain valid and must not be marked as stale.
			snapshot.Reason = "提示：域名隔离设置或记录同步失败，将自动重试。"
		}
	}
	return snapshot, nil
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
