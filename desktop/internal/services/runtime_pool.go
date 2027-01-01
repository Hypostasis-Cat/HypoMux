package services

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

// All mutations are serialized by the lifecycle gate. The runtime bindings
// retain identities for pinned channels, counters and the next inventory.
// Only runtimePool describes the last acknowledged aggregation membership.
func (s *EngineService) reconcileRuntimePool(ctx context.Context, bound, available []AdapterView, delta adapters.BindingDelta) error {
	wanted := poolMembers(s.settings.ApplyPreferences(bound))
	if len(wanted) == 0 {
		return nil
	}
	online := make(map[string]bool, len(available))
	for _, a := range available {
		online[a.ID] = a.Selected && a.Usable()
	}
	hello := s.client.Hello()
	if !slices.Contains(hello.Capabilities, "engine.scheduling") {
		return nil
	}
	s.mu.Lock()
	if !s.runtimeBindingEnabled || s.closing || ctx.Err() != nil {
		s.mu.Unlock()
		return ctx.Err()
	}
	current := s.runtimePool
	// Older cores can replace a nonempty pool, but do not provide the
	// per-flow evidence needed to display the recovery state.
	supportsSuspend := slices.Contains(hello.ModeFeatures[coreModeName(s.runtimeBindingMode)], "pool_suspend")
	active := make(map[string]AdapterView, len(current))
	for _, a := range current {
		active[a.ID] = a
	}
	changed := s.poolUncertain
	next := make([]AdapterView, 0, len(wanted))
	for _, a := range wanted {
		if online[a.ID] {
			// Keep acknowledged bindings during transient DNS or address
			// changes. A different returning binding needs normal preflight.
			if live, ok := active[a.ID]; ok {
				next = append(next, live)
			} else if !delta.Affects(a.ID) {
				next = append(next, a)
				changed = true
			}
			continue
		}
		if !supportsSuspend {
			continue
		}
		if s.linkRecoveries == nil {
			s.linkRecoveries = make(map[string]linkRecovery)
		}
		s.linkRecoveries[a.ID] = linkRecovery{}
	}
	// An inventory reorder must not change a running round-robin cursor.
	if !changed && len(next) == len(current) {
		s.markPoolReturnsLocked(current, time.Now())
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	suspend := len(next) == 0
	send := next
	if suspend {
		// Never send an invalid empty pool, or silently unpause an older Core.
		if !supportsSuspend {
			return nil
		}
		send = current
		if len(send) == 0 {
			send = wanted
		}
	}
	if err := adapters.ValidateSources(send); err != nil {
		return err
	}
	_, strategy, weighted := s.settings.Scheduling()
	payload := map[string]any{"adapters": engineAdapters(send), "strategy": strategy, "weighted": weighted}
	if suspend {
		payload["suspended"] = true
	}
	update, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var previous struct{}
	err := s.client.Request(update, "engine.scheduling", payload, &previous)
	s.mu.Lock()
	if !s.runtimeBindingEnabled || s.closing || ctx.Err() != nil {
		s.mu.Unlock()
		return ctx.Err()
	}
	// A lost acknowledgement may have applied. Resend the desired state on
	// the next scan even when the device has already returned.
	s.poolUncertain = err != nil
	if err == nil {
		s.runtimePool = next
		s.markPoolReturnsLocked(next, time.Now())
	}
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("更新聚合网卡失败：%w", err)
	}
	if s.logs != nil {
		s.logs.RecordEvent("adapter_binding", "pool_updated", map[string]any{"previous_count": len(current), "active_count": len(next), "selected_count": len(wanted)})
	}
	return nil
}

type linkRecovery struct {
	returned, verified time.Time
}

func (s *EngineService) markPoolReturnsLocked(pool []AdapterView, now time.Time) {
	for _, link := range pool {
		if state, ok := s.linkRecoveries[link.ID]; ok && state.returned.IsZero() {
			s.linkRecoveries[link.ID] = linkRecovery{returned: now}
		}
	}
}

// Rejoining the pool is not evidence of a working network. Confirm with
// a reply on a new aggregate flow, without external probe traffic.
func (s *EngineService) linkRecoverySnapshotLocked(t telemetryResult, pool []AdapterView) []observe.LinkRecovery {
	if len(s.linkRecoveries) == 0 {
		return nil
	}
	var result []observe.LinkRecovery
	for _, a := range s.runtimeBindings {
		r, ok := s.linkRecoveries[a.ID]
		if !ok {
			continue
		}
		phase := "waiting"
		if !r.returned.IsZero() && slices.ContainsFunc(pool, func(b AdapterView) bool { return a.ID == b.ID }) {
			phase = "recovering"
			if r.verified.IsZero() {
				for _, item := range t.Adapters {
					if item.Name == a.Name && item.LastPoolFlowAt != nil && item.LastPoolFlowAt.After(r.returned) {
						r.verified = time.Now()
						s.linkRecoveries[a.ID] = r
						break
					}
				}
			}
			if !r.verified.IsZero() {
				if time.Since(r.verified) > 6*time.Second {
					delete(s.linkRecoveries, a.ID)
					continue
				}
				phase = "restored"
			}
		}
		result = append(result, observe.LinkRecovery{Name: a.Name, Phase: phase})
	}
	return result
}
