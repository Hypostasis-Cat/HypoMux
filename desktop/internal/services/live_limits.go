package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// An app's position is its SOCKS class. Reordering a list or changing the
// predicate would attach a new rate to a different running process.
func liveRateChanges(old, next config.LocalPolicy) (map[string]map[string]int, error) {
	restart := errors.New("运行中只能修改已限速应用的速率，其他修改请先停止聚合")
	if len(next.Apps) != len(old.Apps) {
		return nil, restart
	}
	unchanged := next.Clone()
	rates := map[string]map[string]int{}
	for i, a := range old.Apps {
		b := next.Apps[i]
		if a.Download == b.Download && a.Upload == b.Upload {
			continue
		}
		if a.Download == 0 && a.Upload == 0 {
			return nil, restart
		}
		unchanged.Apps[i].Download, unchanged.Apps[i].Upload = a.Download, a.Upload
		rates[fmt.Sprintf("app-%d", i)] = map[string]int{"download_kib": b.Download, "upload_kib": b.Upload}
	}
	if !unchanged.Equal(old) {
		return nil, restart
	}
	return rates, nil
}

func (s *EngineService) SaveLocalPolicy(next config.LocalPolicy) (config.Settings, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return config.Settings{}, err
	}
	defer s.releaseLifecycle()
	current := s.settings.Cached()
	if err := next.Validate(current.DefaultOutbound); err != nil {
		return config.Settings{}, err
	}
	s.mu.Lock()
	active, mode, running := s.runtimeBindingEnabled, s.runtimeBindingMode, s.runtimeLocal
	unavailable := s.closing || s.runtimeBindingRecovery != nil || s.runtimeBindingRefresh
	s.mu.Unlock()
	if unavailable {
		return config.Settings{}, errors.New("正在切换网络状态，请稍后重试")
	}
	persist := func() (config.Settings, error) {
		return s.settings.UpdateFields(config.Settings{Local: next}, []string{"local_policy"})
	}
	if !active {
		return persist()
	}
	if mode != "tun" || !running.Equal(current.Local) || !s.client.Hello().LocalPolicy {
		return config.Settings{}, errors.New("请停止聚合后再修改本地策略")
	}
	rates, err := liveRateChanges(current.Local, next)
	if err != nil {
		return config.Settings{}, err
	}
	if len(rates) == 0 {
		return current.Settings, nil
	}
	var saved config.Settings
	err = commitScheduling(ctx, s.client.Request, map[string]any{"app_limits": rates}, func() error {
		var e error
		saved, e = persist()
		return e
	})
	if err != nil {
		return config.Settings{}, err
	}
	s.mu.Lock()
	s.runtimeLocal = saved.Local.Clone()
	s.mu.Unlock()
	return saved, nil
}
