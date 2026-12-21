package services

import (
	"context"
	"fmt"
	"slices"
	"time"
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
	available, err := s.adaptersForEdit(ctx)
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
	if err = s.settings.SetEgressAllowed(id, allow, available); err != nil {
		return nil, err
	}
	return s.settings.ApplyPreferences(available), nil
}
