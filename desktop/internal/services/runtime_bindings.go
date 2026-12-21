package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/hotspot"
)

const (
	runtimeBindingPollInterval  = 5 * time.Second
	runtimeBindingRestartLimit  = 3
	runtimeBindingRestartWindow = 10 * time.Minute
)

// Survives a failed automatic restart, including its original hotspot intent.
// Explicit Start/Stop clears it before waiting for the lifecycle gate.
type runtimeBindingRecovery struct {
	hotspot         *HotspotConfig
	hotspotRevision uint64
	cause           string
	changes         []adapters.BindingChange
	waiting         bool
	failures        int
	retryAt         time.Time
}

// Both kinds of automatic restart must preserve the running worker's
// configuration. Preferences may already describe a different future hotspot.
func captureRecovery(session *hotspotSession, revision uint64) *runtimeBindingRecovery {
	recovery := &runtimeBindingRecovery{hotspotRevision: revision}
	if session != nil && session.snapshot().State == "running" {
		config := session.config
		recovery.hotspot = &config
	}
	return recovery
}

func (s *EngineService) restoreHotspot(ctx context.Context, recovery *runtimeBindingRecovery, actions runtimeBindingActions) error {
	if err := ctx.Err(); err != nil || recovery.hotspot == nil {
		return err
	}
	err := s.hotspotLifecycle.Start(ctx, recovery.hotspotRevision, func(ctx context.Context) error {
		return actions.hotspot(ctx, *recovery.hotspot)
	})
	// An explicit stop or a newer manual start supersedes restoration.
	if errors.Is(err, hotspot.ErrCanceled) || errors.Is(err, hotspot.ErrBusy) {
		return nil
	}
	return err
}

// The service owns this monitor, so hiding the WebView or starting silently
// cannot suspend binding recovery. Explicitly stopped sessions do not scan.
func (s *EngineService) watchRuntimeBindings() {
	defer close(s.bindingMonitorDone)
	ticker := time.NewTicker(runtimeBindingPollInterval)
	defer ticker.Stop()
	s.runRuntimeBindingMonitor(s.client.Done(), ticker.C)
}

func (s *EngineService) runRuntimeBindingMonitor(done <-chan struct{}, ticks <-chan time.Time) {
	for {
		select {
		case <-done:
			return
		case <-ticks:
			s.scheduleRuntimeBindingRefresh()
		}
	}
}

func (s *EngineService) availableRuntimeAdapters() ([]AdapterView, error) {
	if s.runtimeAdapters != nil {
		return s.runtimeAdapters()
	}
	return s.adapters.List()
}

// Track explicit NIC channels as well as the aggregation pool and TUN DNS
// uplink. An unrelated interface or route change cannot trigger a restart.
func (s *EngineService) rememberRuntimeBindingsLocked(mode string, selected []AdapterView, dns AdapterView) {
	s.runtimeBindings = adapters.Clone(selected)
	s.runtimeFixedCount = 0
	if mode == "tun" {
		if dns.ID != "" && !slices.ContainsFunc(selected, func(a AdapterView) bool { return a.ID == dns.ID }) {
			s.runtimeBindings = append(s.runtimeBindings, dns.Clone())
		}
		// TUN opens named channels at startup. Their bindings stay fixed
		// even if the scheduler later removes the NIC from its live pool.
		s.runtimeFixedCount = len(s.runtimeBindings)
	}
	s.runtimeBindingMode = mode
	s.runtimeBindingEnabled = true
	s.runtimeBindingNotice = ""
	s.bindingReview = bindingReview{}
}

// All historic identities remain reserved for counters and existing flows.
// Only startup TUN channels, DNS and the latest scheduler pool can receive
// new work. A retired pool-only device must not cause a reconnect.
func (s *EngineService) rememberAdditionalRuntimeBindings(selected []AdapterView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.runtimeBindingEnabled {
		return
	}
	registered := make(map[string]int, len(s.runtimeBindings))
	for i := range s.runtimeBindings {
		registered[s.runtimeBindings[i].ID] = i
		if i >= s.runtimeFixedCount {
			s.runtimeBindings[i].Selected = false
		}
	}
	for _, a := range selected {
		if i, ok := registered[a.ID]; !ok {
			registered[a.ID] = len(s.runtimeBindings)
			s.runtimeBindings = append(s.runtimeBindings, a.Clone())
		} else if i >= s.runtimeFixedCount {
			s.runtimeBindings[i] = a.Clone()
		}
	}
}

func (s *EngineService) monitoredBindingsLocked() []AdapterView {
	live := make([]AdapterView, 0, len(s.runtimeBindings))
	for i, a := range s.runtimeBindings {
		if i < s.runtimeFixedCount || a.Selected {
			live = append(live, a)
		}
	}
	return live
}

// A running session keeps working on its old binding, so holding back a restart
// is safe. The window ages out, which lets a genuine later change still recover.
func (s *EngineService) allowRuntimeBindingRestart(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runtimeBindingRestarts = slices.DeleteFunc(s.runtimeBindingRestarts, func(at time.Time) bool {
		return now.Sub(at) >= runtimeBindingRestartWindow
	})
	if len(s.runtimeBindingRestarts) >= runtimeBindingRestartLimit {
		return false
	}
	s.runtimeBindingRestarts = append(s.runtimeBindingRestarts, now)
	return true
}

// Explicit Start/Stop wins over a pending automatic recovery. In particular,
// a late scan may never restart aggregation after the user pressed Stop.
func (s *EngineService) cancelRuntimeBindingRefresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recoveryIntent++
	if s.compatibility.cancel != nil {
		s.compatibility.cancel()
	}
	s.runtimeBindingEnabled = false
	s.runtimeBindingRecovery = nil
	s.runtimeBindingRestarts = nil
	s.bindingReview = bindingReview{}
	if s.runtimeBindingCancel != nil {
		// Serialize cancellation with the startup commit so it cannot re-enable
		// monitoring after an explicit Stop has already revoked recovery.
		s.runtimeBindingCancel()
	}
}

func (s *EngineService) scheduleRuntimeBindingRefresh() {
	s.mu.Lock()
	if !s.runtimeBindingEnabled || s.closing || s.runtimeBindingRefresh ||
		len(s.runtimeBindings) == 0 {
		s.mu.Unlock()
		return
	}
	select {
	case s.lifecycleGate <- struct{}{}:
	default:
		s.mu.Unlock()
		return
	}
	// Include cleanup and restoration of an already-owned hotspot. Stop can
	// cancel this background transaction rather than wait for its deadline.
	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	s.runtimeBindingRefresh, s.runtimeBindingCancel = true, cancel
	s.mu.Unlock()
	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			s.runtimeBindingRefresh, s.runtimeBindingCancel = false, nil
			s.mu.Unlock()
			s.releaseLifecycle()
		}()
		if err := s.refreshRuntimeBindings(ctx, s.runtimeBindingActions()); err != nil && !errors.Is(err, context.Canceled) {
			s.setRuntimeBindingNotice("提示：自动更新网卡绑定未完成："+err.Error(), "refresh_failed")
		}
	}()
}

type runtimeBindingActions struct {
	status  func(context.Context) (string, error)
	stop    func(context.Context) error
	start   func(context.Context, string) error
	hotspot func(context.Context, HotspotConfig) error
}

func (s *EngineService) runtimeBindingActions() runtimeBindingActions {
	return runtimeBindingActions{
		status: func(ctx context.Context) (string, error) {
			var state engineStatusResult
			err := s.client.Request(ctx, "engine.status", nil, &state)
			return state.Engine.State, err
		},
		stop:  func(ctx context.Context) error { _, err := s.stopLocked(ctx); return err },
		start: func(ctx context.Context, mode string) error { _, err := s.startLocked(ctx, mode); return err },
		hotspot: func(ctx context.Context, config HotspotConfig) error {
			_, err := s.startHotspotLocked(ctx, config)
			return err
		},
	}
}

// lifecycleGate is held from the fresh OS scan through resource cleanup and
// activation. A full owned-session restart retires explicit channels, DNS/DoH
// pools, NAT64 cache, WFP rules and the sidecar's DNS source binding together.
func (s *EngineService) refreshRuntimeBindings(ctx context.Context, actions runtimeBindingActions) error {
	hotspotRevision := s.hotspotLifecycle.Revision()
	s.mu.Lock()
	previous, mode := s.monitoredBindingsLocked(), s.runtimeBindingMode
	recovery := s.runtimeBindingRecovery
	closing := s.closing
	enabled := s.runtimeBindingEnabled
	session := s.hotspot
	s.mu.Unlock()
	if closing || !enabled || len(previous) == 0 || (recovery != nil && time.Now().Before(recovery.retryAt)) {
		return nil
	}
	available, err := s.availableRuntimeAdapters()
	if err != nil {
		s.mu.Lock()
		s.bindingReview.pending = adapters.BindingDelta{}
		s.mu.Unlock()
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	delta, missing := adapters.DiffBindings(previous, available)
	if recovery == nil {
		changes := s.reviewRuntimeChanges(ctx, delta, missing)
		if len(changes) == 0 {
			return ctx.Err()
		}
		ready, err := s.preflightRebind(ctx, actions, mode, available)
		if !ready || err != nil {
			return err
		}
		recovery = captureRecovery(session, hotspotRevision)
		recovery.changes, recovery.cause = changes, bindingCause(changes)
	} else {
		// A failed restart still needs to resume even when the original
		// address returns. Preserve the initial cause throughout all retries.
		hasSelected := slices.ContainsFunc(available, func(a AdapterView) bool { return a.Selected && a.Usable() })
		s.mu.Lock()
		recovery.waiting = !hasSelected
		s.mu.Unlock()
		if !hasSelected {
			s.setRuntimeBindingNotice("提示：等待已选网卡恢复可用地址", "waiting_for_adapter")
			return nil
		}
	}
	s.mu.Lock()
	if !s.runtimeBindingEnabled || s.closing || ctx.Err() != nil {
		s.mu.Unlock()
		return ctx.Err()
	}
	s.runtimeBindingRecovery = recovery
	s.mu.Unlock()
	if s.logs != nil {
		s.logs.RecordEvent("adapter_binding", "refresh_requested", map[string]any{"mode": mode, "changes": recovery.changes, "cause": recovery.cause, "attempt": recovery.failures + 1})
	}
	if err := actions.stop(ctx); err != nil {
		s.mu.Lock()
		recovery.failedAt(time.Now())
		s.mu.Unlock()
		return fmt.Errorf("清理旧绑定失败：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := actions.start(ctx, mode); err != nil {
		s.mu.Lock()
		recovery.failedAt(time.Now())
		s.mu.Unlock()
		return fmt.Errorf("建立新绑定失败：%w", err)
	}
	s.mu.Lock()
	if s.runtimeBindingRecovery == recovery {
		outstanding, _ := adapters.DiffBindings(s.monitoredBindingsLocked(), available)
		s.bindingReview.restarted(delta, outstanding, time.Now())
		s.runtimeBindingRecovery = nil
	}
	s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.restoreHotspot(ctx, recovery, actions); err != nil {
		return fmt.Errorf("聚合已恢复，恢复原热点失败：%w", err)
	}
	s.setRuntimeBindingNotice("", "")
	if s.logs != nil {
		s.logs.RecordEvent("adapter_binding", "refresh_completed", map[string]any{"mode": mode, "cause": recovery.cause, "attempt": recovery.failures + 1})
	}
	return nil
}

func (s *EngineService) reviewRuntimeChanges(ctx context.Context, delta adapters.BindingDelta, missing error) []adapters.BindingChange {
	s.mu.Lock()
	if !s.runtimeBindingEnabled || s.closing || ctx.Err() != nil {
		s.mu.Unlock()
		return nil
	}
	decision, trigger := s.bindingReview.observe(delta, time.Now())
	s.mu.Unlock()
	switch {
	case missing != nil:
		s.setRuntimeBindingNotice("提示："+missing.Error(), "waiting_for_adapter")
	case decision == bindingRepeated:
		s.setRuntimeBindingNotice("提示：上次重新绑定后仍检测到相同变化，已保留当前连接并暂缓重复重启。", "refresh_unchanged")
	case decision == bindingConfirm:
		s.setRuntimeBindingNotice("", "")
	default:
		return trigger.Changes()
	}
	return nil
}

func (s *EngineService) preflightRebind(ctx context.Context, actions runtimeBindingActions, mode string, available []AdapterView) (bool, error) {
	state, err := actions.status(ctx)
	if err != nil {
		return false, err
	}
	if state != "running" && state != "degraded" {
		return false, nil
	}
	// The next startup re-enumerates the devices after cleanup. Reject
	// conflicts already visible now before tearing down a usable session
	// or spending a restart attempt. A missing unrelated pool member
	// remains legal, but a missing pinned exit must block a TUN restart.
	cfg, revisions := s.settings.Read()
	_, planErr := planForStart(cfg, available, mode == "tun")
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if !s.settings.Revisions().SamePlan(revisions, mode) {
		return false, nil // Retry against a consistent profile on the next scan.
	}
	if planErr != nil {
		s.setRuntimeBindingNotice("提示：已暂缓重新绑定，当前会话保持运行。"+planErr.Error(), "refresh_blocked")
		return false, nil
	}
	if !s.allowRuntimeBindingRestart(time.Now()) {
		s.setRuntimeBindingNotice("提示：网卡配置短时间内反复变化，已暂停自动重新绑定，稍后会自动重试；也可以手动停止后重新启动", "refresh_suspended")
		return false, nil
	}
	return true, nil
}

func (s *EngineService) setRuntimeBindingNotice(notice, event string) {
	s.mu.Lock()
	changed := s.runtimeBindingNotice != notice
	s.runtimeBindingNotice = notice
	s.mu.Unlock()
	if changed && event != "" && s.logs != nil {
		s.logs.RecordEvent("adapter_binding", event, map[string]any{"message": notice})
	}
}
