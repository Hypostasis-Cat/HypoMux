package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// SharingPlan lives only in the Agent process. Do not put preferences or
// session identifiers in approval receipts or external request parameters.
type SharingPlan struct {
	start       bool
	preferences HotspotConfig
	session     string
	revision    uint64
	scope       NetworkScope
}

var ErrHotspotPreferences = errors.New("请先在桌面端保存有效的热点名称、密码和频段")
var ErrHotspotUnavailable = errors.New("请先确认 TUN 聚合正在运行，且没有其他热点或待清理的会话")
var ErrNoHotspot = errors.New("当前没有可停止的 HypoMux 热点，请用 hotspot status 核对")

func (change SharingPlan) readyToStart(current HotspotStatus) bool {
	ended := current.State == "stopped" || current.State == "failed"
	clean := current.SessionID == "" || current.CleanupComplete
	return ended && clean && current.Ready && change.scope.Active && change.scope.Mode == "tun"
}

func (s *EngineService) PrepareSharing(start bool) (SharingPlan, HotspotStatus, error) {
	change := SharingPlan{start: start, revision: s.hotspotLifecycle.Revision(), scope: s.NetworkScope()}
	current := s.HotspotStatus()
	change.session = current.SessionID
	if change.scope.Busy || s.hotspotLifecycle.Starting() {
		return SharingPlan{}, current, ErrHotspotUnavailable
	}
	if start {
		if !change.readyToStart(current) {
			return SharingPlan{}, current, ErrHotspotUnavailable
		}
		prefs, err := s.HotspotPreferences()
		if err != nil || prefs.Validate() != nil {
			return SharingPlan{}, current, ErrHotspotPreferences
		}
		change.preferences = prefs
	} else if current.State != "running" || change.session == "" {
		return SharingPlan{}, current, ErrNoHotspot
	}
	return change, current, nil
}

// This string is exclusively for the trusted native prompt.
func (change SharingPlan) Prompt(status HotspotStatus) string {
	if change.start {
		return fmt.Sprintf("开启 Windows 移动热点 %q，使用已保存的密码和频段 %s 共享当前 TUN 聚合出口。持有密码的设备可以接入并消耗流量。", change.preferences.SSID, change.preferences.Band)
	}
	return fmt.Sprintf("停止当前 HypoMux 热点 %q，断开 %d 台设备，不停止聚合。", status.SSID, status.Clients)
}

func (s *EngineService) checkSharing(ctx context.Context, change SharingPlan, approved ApprovedPlan) error {
	if change.start {
		inventory, err := s.adaptersForEdit(ctx)
		if err != nil || !approved.Adapters.Matches(inventory) {
			return config.ErrPlanChanged
		}
		prefs, err := s.HotspotPreferences()
		if err != nil || prefs != change.preferences || prefs.Validate() != nil {
			return config.ErrPlanChanged
		}
	}
	current := s.HotspotStatus()
	prefs, rev := s.settings.ObserveWithRevisions()
	if prefs.DisableExternalControl || prefs.DisableCLIHotspot || rev.Automation != approved.Automation ||
		!rev.SamePlan(approved.Revisions, "tun") || !change.scope.Matches(s.NetworkScope()) ||
		change.revision != s.hotspotLifecycle.Revision() || current.SessionID != change.session {
		return config.ErrPlanChanged
	}
	if change.start {
		if !change.readyToStart(current) {
			return config.ErrPlanChanged
		}
	} else if change.session == "" || current.State != "running" {
		return config.ErrPlanChanged
	}
	return ctx.Err()
}

func (s *EngineService) ApplySharing(ctx context.Context, change SharingPlan, approved ApprovedPlan) (HotspotStatus, error) {
	if change.start {
		return s.startHotspot(ctx, change.preferences, change.revision, func(ctx context.Context) error {
			return s.checkSharing(ctx, change, approved)
		})
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return s.HotspotStatus(), err
	}
	defer s.releaseLifecycle()
	// Unlike the desktop emergency stop, a delayed external request may
	// affect only the exact worker the user saw, never a newer startup.
	if err := s.checkSharing(ctx, change, approved); err != nil {
		return s.HotspotStatus(), err
	}
	finish := s.hotspotLifecycle.BeginStop()
	defer finish()
	return s.stopHotspotLocked(ctx)
}
