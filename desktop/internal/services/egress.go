package services

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
)

// SetEgressAllowed is deliberately separate from changing pool membership.
// Removing a member from the scheduler must not break an explicit route or
// tear down in-flight sessions. A grant alone never creates a binding.
func (s *EngineService) SetEgressAllowed(id string, allow bool) ([]AdapterView, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return nil, err
	}
	defer s.releaseLifecycle()
	available, err := s.availableRuntimeAdapters()
	if err != nil {
		return nil, err
	}
	if !allow {
		s.mu.Lock()
		bound := s.runtimeBindingEnabled && slices.ContainsFunc(s.runtimeBindings, func(a AdapterView) bool { return a.ID == id })
		s.mu.Unlock()
		if bound {
			return nil, fmt.Errorf("这张网卡仍有运行中的绑定，请先停止聚合再取消出口权限")
		}
	}
	// Lock order is shared with routing edits, so validating a rule and
	// revoking its destination cannot race across two windows.
	routingMutationMu.Lock()
	defer routingMutationMu.Unlock()
	if err = s.settings.setEgressAllowed(id, allow, available); err != nil {
		return nil, err
	}
	return s.availableRuntimeAdapters()
}

func (s *SettingsService) setEgressAllowed(id string, allow bool, available []AdapterView) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneSettings(s.settings)
	exists := slices.ContainsFunc(available, func(a AdapterView) bool { return a.ID == id && a.Operational })
	if id == "" || (allow && !exists) {
		return fmt.Errorf("网卡当前不可用，请刷新网卡列表")
	}
	if slices.Contains(allowedExits(next), id) == allow {
		return nil
	}
	if allow {
		next.AllowedAdapterIDs = append(next.AllowedAdapterIDs, id)
	} else {
		if slices.Contains(next.SelectedAdapterIDs, id) && exists {
			return fmt.Errorf("请先将这张网卡移出聚合，再取消出口权限")
		}
		if err := checkRevocation(next, id, available); err != nil {
			return err
		}
		remove := func(v string) bool { return v == id }
		next.AllowedAdapterIDs = slices.DeleteFunc(next.AllowedAdapterIDs, remove)
		// The explicit 'forget' action also works when the device is unplugged.
		next.SelectedAdapterIDs = slices.DeleteFunc(next.SelectedAdapterIDs, remove)
		if !exists {
			delete(next.AdapterWeights, id)
		}
	}
	return s.commitLocked(next)
}

func checkRevocation(settings AppSettings, id string, available []AdapterView) error {
	links := planLinks(available)
	before := networkplan.Targets(links)
	for i := range links {
		if links[i].ID == id {
			links[i].Member = false
			links[i].Allowed = false
		}
	}
	after := networkplan.Targets(links)
	var dependent []string
	for _, ref := range exitReferences(settings) {
		// Unrelated, already offline links must not prevent the user from
		// revoking an unused link. Direct references also count when offline.
		if ref.Target == "nic_"+id || (slices.Contains(before[ref.Target], id) && len(after[ref.Target]) == 0) {
			dependent = append(dependent, ref.Label)
		}
	}
	if len(dependent) > 0 {
		if len(dependent) > 5 {
			dependent = append(dependent[:5], fmt.Sprintf("另有 %d 项", len(dependent)-5))
		}
		return fmt.Errorf("请先更改这些项目的出口：%s", strings.Join(dependent, "、"))
	}
	return nil
}
