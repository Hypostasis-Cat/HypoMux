package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/steamregion"
)

type SteamCDNEntry struct {
	RegionCell       int       `json:"region_cell,omitempty"`
	ProbeBPS         float64   `json:"probe_bps"`
	ProbedAt         time.Time `json:"probed_at"`
	AdmissionReason  string    `json:"admission_reason,omitempty"`
	Source           string    `json:"source,omitempty"`
	EvaluatedAt      time.Time `json:"evaluated_at"`
	SwitchedBytes    uint64    `json:"switched_bytes"`
	OriginalBytes    uint64    `json:"original_bytes"`
	SwitchedBPS      float64   `json:"switched_bps"`
	SwitchedActive   int       `json:"switched_active"`
	TransferFailures uint64    `json:"transfer_failures"`

	DecisionReason        string  `json:"decision_reason,omitempty"`
	Validated             bool    `json:"validated"`
	Preferred             bool    `json:"preferred"`
	TotalBPS              float64 `json:"total_bps"`
	ActiveConnections     int     `json:"active_connections"`
	SuccessfulConnections uint64  `json:"successful_connections"`
	EffectiveBytes        uint64  `json:"effective_bytes"`

	Adapter       string    `json:"adapter"`
	Domain        string    `json:"domain"`
	Port          string    `json:"port"`
	IP            string    `json:"ip"`
	DownloadBPS   float64   `json:"download_bps"`
	Samples       uint64    `json:"samples"`
	Selections    uint64    `json:"selections"`
	CooldownUntil time.Time `json:"cooldown_until"`
	ExpiresAt     time.Time `json:"expires_at"`
}

type SteamCDNDiagnostic struct {
	Domain  string    `json:"domain"`
	Adapter string    `json:"adapter"`
	IP      string    `json:"ip"`
	Stage   string    `json:"stage"`
	At      time.Time `json:"at"`
}

type SteamCDNStatus struct {
	RegionSupported bool                `json:"region_supported,omitempty"`
	RegionTarget    int                 `json:"region_target,omitempty"`
	RegionSwitches  uint64              `json:"region_switches,omitempty"`
	Region          *steamregion.Report `json:"region,omitempty"`
	RuntimeState    string              `json:"runtime_state"`
	SpeedProbeBytes int                 `json:"speed_probe_bytes"`
	SpeedProbeLimit int                 `json:"speed_probe_limit"`
	CoreVersion     string              `json:"core_version,omitempty"`
	CoreCommit      string              `json:"core_commit,omitempty"`
	ConfiguredMode  string              `json:"configured_mode,omitempty"`

	AccountingVersion int       `json:"accounting_version"`
	StartedAt         time.Time `json:"started_at"`
	SampledAt         time.Time `json:"sampled_at"`
	SwitchedBytes     uint64    `json:"switched_bytes"`
	OriginalBytes     uint64    `json:"original_bytes"`
	TransferFailures  uint64    `json:"transfer_failures"`

	StageCounts           map[string]uint64 `json:"stage_counts"`
	EffectiveReplacements uint64            `json:"effective_replacements"`

	Recognized   uint64               `json:"recognized"`
	Diagnostics  []SteamCDNDiagnostic `json:"diagnostics"`
	Available    bool                 `json:"available"`
	Enabled      bool                 `json:"enabled"`
	Probing      int                  `json:"probing"`
	Replacements uint64               `json:"replacements"`
	Fallbacks    uint64               `json:"fallbacks"`
	Entries      []SteamCDNEntry      `json:"entries"`
}

func (s *EngineService) SteamCDNStatus(reset bool) (SteamCDNStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !reset {
		s.mu.Lock()
		generation := s.runtimeGeneration
		s.mu.Unlock()
		status, err := s.configureSteamCDN(ctx, nil, false)
		if err == nil && s.settings.Observation().SteamCDNEnabled {
			report := s.steamRegions.Read(time.Now())
			status.Region = &report
		}
		if !s.isCurrentGeneration(generation) {
			return SteamCDNStatus{}, errStaleRuntimeSample
		}
		return status, err
	}
	if err := s.acquireLifecycle(ctx); err != nil {
		return SteamCDNStatus{}, err
	}
	defer s.releaseLifecycle()
	if s.logs != nil {
		if status, err := s.steamForLog(ctx); err == nil {
			s.logs.RecordEvent("steam_cdn", "before_reset", map[string]any{"status": status})
		}
	}
	return s.configureSteamCDN(ctx, nil, true)
}

// Only the Agent's periodic sample may update the running Core. UI polling
// is read-only; closing the toolbox does not turn off regional ranking.
func (s *EngineService) syncSteamRegion(ctx context.Context, generation uint64, status SteamCDNStatus) {
	if !status.RegionSupported || !status.Enabled || status.StartedAt.IsZero() || ctx.Err() != nil {
		return
	}
	now := time.Now()
	s.mu.Lock()
	if generation != s.runtimeGeneration || s.closing || s.transitionPhase != "" || s.regionSession.Equal(status.StartedAt) && now.Sub(s.regionSynced) < 10*time.Second {
		s.mu.Unlock()
		return
	}
	s.regionSynced, s.regionSession = now, status.StartedAt
	s.mu.Unlock()
	report := s.steamRegions.Read(now)
	if !s.isCurrentGeneration(generation) || ctx.Err() != nil {
		return
	}
	cell := 0
	if !report.LatestAt.IsZero() && now.Sub(report.LatestAt) < 10*time.Minute {
		cell = report.Latest
	}
	if cell == 0 && report.Target == 0 && status.RegionTarget == 0 {
		return
	}
	hint := map[string]any{"started_at": status.StartedAt, "cell": cell, "since": report.LatestAt, "target": report.Target, "peers": report.Peers}
	step, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	// Old/restarted Cores ignore stale hints. Failed updates expire naturally.
	var result SteamCDNStatus
	_ = s.client.Request(step, "steam_cdn.configure", map[string]any{"region": hint}, &result)
}

// A best-effort log entry must never consume the network cleanup budget.
func (s *EngineService) steamForLog(parent context.Context) (SteamCDNStatus, error) {
	ctx, cancel := context.WithTimeout(parent, 300*time.Millisecond)
	defer cancel()
	return s.configureSteamCDN(ctx, nil, false)
}

// Keep runtime changes and persistence serialized with lifecycle operations.
// Only this field is persisted, preserving unrelated settings and routing.
func (s *EngineService) SetSteamCDNEnabled(enabled bool) (config.Profile, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return config.Profile{}, err
	}
	defer s.releaseLifecycle()
	previous := s.settings.Observation().SteamCDNEnabled
	if s.logs != nil {
		if status, e := s.steamForLog(ctx); e == nil {
			s.logs.RecordEvent("steam_cdn", "before_toggle", map[string]any{"status": status, "next_enabled": enabled})
		}
	}
	if _, err := s.configureSteamCDN(ctx, &enabled, false); err != nil {
		return config.Profile{}, err
	}
	next, err := s.settings.SetSteamCDNEnabled(enabled)
	if err != nil {
		rollback, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if _, restoreErr := s.configureSteamCDN(rollback, &previous, false); restoreErr != nil {
			return config.Profile{}, errors.Join(err, fmt.Errorf("恢复 Steam 优选状态失败：%w", restoreErr))
		}
		return config.Profile{}, err
	}
	return next, nil
}

func (s *EngineService) configureSteamCDN(ctx context.Context, enabled *bool, reset bool) (SteamCDNStatus, error) {
	result := SteamCDNStatus{RuntimeState: "offline", Entries: []SteamCDNEntry{}}
	hello := s.client.Hello()
	if hello.ProtocolVersion == 0 {
		return result, nil
	}
	result.CoreVersion, result.CoreCommit = hello.EngineVersion, hello.Commit
	result.ConfiguredMode = s.settings.Observation().Mode
	if !slices.Contains(hello.Capabilities, "steam_cdn.configure") {
		result.RuntimeState = "unsupported"
		if enabled != nil && *enabled {
			return result, errors.New("当前 Core 不支持 Steam 下载优选，请更新核心")
		}
		return result, nil
	}
	params := map[string]any{"reset": reset}
	if enabled != nil {
		params["enabled"] = *enabled
	}
	if err := s.client.Request(ctx, "steam_cdn.configure", params, &result); err != nil {
		return result, err
	}
	result.CoreVersion, result.CoreCommit = hello.EngineVersion, hello.Commit
	result.ConfiguredMode = s.settings.Observation().Mode
	result.Available = true
	result.RuntimeState = "stopped"
	if !result.StartedAt.IsZero() {
		result.RuntimeState = "disabled"
	}
	if result.Enabled {
		result.RuntimeState = "running"
	}
	return result, nil
}
