package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// The two fallback decisions belong to a running TUN session. They survive
// its automatic restarts, never an explicit start or stop.
type compatibilityRecovery struct {
	cancel                   context.CancelFunc
	dnsFallback, wfpFallback bool
	notice                   string
}

type compatibilityEvent struct {
	dns      *dnsFallbackEvent
	wfpError string
}

func (s *EngineService) resetCompatibilityLocked() {
	if s.compatibility.cancel == nil && !s.runtimeBindingRefresh {
		s.compatibility = compatibilityRecovery{}
	}
}

func (c *compatibilityRecovery) accept(event compatibilityEvent, cfg config.Profile) bool {
	if c.cancel != nil || cfg.Mode != "tun" {
		return false
	}
	if dns := event.dns; dns != nil {
		if c.dnsFallback || cfg.DNSPolicy == "custom" || dns.Policy == "custom" || cfg.DNSPolicy == "dot" || dns.Policy == "dot" {
			return false
		}
		c.dnsFallback = true
		return true
	}
	if c.wfpFallback || !cfg.StrictRoute || !isWFPCompatibilityError(event.wfpError) {
		return false
	}
	c.wfpFallback = true
	return true
}

// A rebind or user stop can win the lifecycle gate while the event waits.
// Verify the original session again before touching any policy or resources.
func (s *EngineService) recoverCompatibility(event compatibilityEvent) {
	s.restartForCompatibility(event, s.runtimeBindingActions())
}

func (s *EngineService) restartForCompatibility(event compatibilityEvent, actions runtimeBindingActions) {
	s.mu.Lock()
	generation, intent := s.runtimeGeneration, s.recoveryIntent
	eligible := s.runtimeBindingEnabled && s.runtimeBindingMode == "tun" && !s.closing && s.transitionPhase == ""
	s.mu.Unlock()
	if !eligible {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	cfg, revisions := s.settings.Read()
	s.mu.Lock()
	candidate := s.compatibility
	if s.runtimeGeneration != generation || s.recoveryIntent != intent || !s.runtimeBindingEnabled || s.closing || !candidate.accept(event, cfg) {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	// Do not spend a fallback or release a running TUN if the planned
	// replacement already has a known conflict (for example a lost DNS NIC).
	available, err := s.availableRuntimeAdapters()
	if err == nil {
		_, err = planForStart(cfg, available, true)
	}
	// OS enumeration and route discovery must not delay an interactive Stop.
	// Check the session, saved plan and hotspot again when acquiring ownership.
	if acquireErr := s.acquireLifecycle(ctx); acquireErr != nil {
		return
	}
	defer s.releaseLifecycle()
	if ctx.Err() != nil || !s.settings.Revisions().SamePlan(revisions, "tun") {
		return
	}
	hotspotRevision := s.hotspotLifecycle.Revision()
	s.mu.Lock()
	candidate = s.compatibility
	if s.recoveryIntent != intent || s.runtimeGeneration != generation || !s.runtimeBindingEnabled || s.closing ||
		s.transitionPhase != "" || s.runtimeBindingRecovery != nil || !candidate.accept(event, cfg) {
		s.mu.Unlock()
		return
	}
	if err != nil {
		s.compatibility.notice = "提示：已暂缓兼容模式重启。" + err.Error()
		s.mu.Unlock()
		return
	}
	candidate.cancel, candidate.notice = cancel, ""
	s.compatibility = candidate
	session := s.hotspot
	s.mu.Unlock()
	recovery := captureRecovery(session, hotspotRevision)

	// Registry, disk, logging and Core calls must never hold the runtime lock.
	category, label := "wfp_compatibility", "WFP"
	fields := map[string]any{"reason": event.wfpError}
	success := "提示：检测到当前设备的 WFP 严格路由不兼容，本次已降级兼容 TUN 并完成一次受控重启"
	if dns := event.dns; dns != nil {
		category, label = "dns_compatibility", "DoH"
		fields = map[string]any{"adapter": dns.Adapter, "policy": dns.Policy, "reason": dns.Reason}
		success = "提示：检测到当前网络的 DoH 不兼容，已自动切换传统 DNS 并完成一次受控重启"
	} else if err := s.settings.RememberWFPCompatibilityFailure(event.wfpError); err != nil && s.logs != nil {
		s.logs.RecordEvent(category, "remember_failed", map[string]any{"message": err.Error()})
	}
	if s.logs != nil {
		s.logs.RecordEvent(category, "restart_requested", fields)
	}
	stopErr := ctx.Err()
	if stopErr == nil {
		stopErr = actions.stop(ctx)
	}
	var startErr error
	if stopErr == nil {
		if startErr = ctx.Err(); startErr == nil {
			startErr = actions.start(ctx, "tun")
		}
	}
	stage, notice := "restart_completed", success
	if stopErr != nil || startErr != nil {
		stage = "restart_failed"
		notice = "提示：" + label + " 兼容模式重启失败，请检查当前网络状态和日志后重试"
		fields = map[string]any{"stop_error": errorText(stopErr), "start_error": errorText(startErr)}
	} else if err := s.restoreHotspot(ctx, recovery, actions); err != nil {
		stage = "hotspot_restore_failed"
		notice = "提示：" + label + " 兼容模式已生效，但未能恢复原热点。请在工具箱检查热点状态。"
	}
	s.mu.Lock()
	s.compatibility.cancel = nil
	current := s.recoveryIntent == intent
	if current {
		s.compatibility.notice = notice
	}
	s.mu.Unlock()
	if current && s.logs != nil {
		s.logs.RecordEvent(category, stage, fields)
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

// RepairWFP is an explicit settings action. It never elevates the WebView2
// host: the installed service is preferred, with the authenticated runas Core
// retained as the development fallback.
func (s *EngineService) RepairWFP() (WFPRepairResult, error) {
	lifecycleCtx, lifecycleCancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer lifecycleCancel()
	release, err := s.acquireIdle(lifecycleCtx)
	if err != nil {
		return WFPRepairResult{}, fmt.Errorf("无法确认网络空闲，未执行 WFP/BFE 修复：%w", err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	hello, err := s.client.EnsureElevated(ctx)
	if err != nil {
		return WFPRepairResult{}, err
	}
	defer func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		s.client.Shutdown(shutdownCtx)
	}()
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
	return result, nil
}
