package services

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// Use the lifecycle gate for both runtime updates and persistence, preventing
// a queued edit from racing start/stop or another configuration transaction.
func (s *EngineService) saveRuntimeSelection(mode string, weighted bool, adapters []AdapterView) ([]AdapterView, error) {
	strategy, _ := config.NormalizeStrategy("", weighted)
	return s.SaveScheduling(mode, strategy, adapters)
}

// Enumeration can outlive the operation or overlap an exit request. Check
// both before using the result to change Core state or the saved profile.
func (s *EngineService) adaptersForEdit(ctx context.Context) ([]AdapterView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	available, err := s.scanForChange(ctx, nil)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return nil, fmt.Errorf("HypoMux 正在退出")
	}
	if s.runtimeBindingRecovery != nil {
		return nil, fmt.Errorf("网卡绑定正在恢复，请稍后重试")
	}
	return available, nil
}

// Diagnostics owns only the selected IDs. Resolve the current adapters and
// preserve mode, strategy and weights at commit time, including queued edits.
func (s *EngineService) SaveDiagnosticSelection(ids []string) ([]AdapterView, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	release, err := s.acquireIdle(ctx)
	if err != nil {
		return nil, fmt.Errorf("请先停止聚合，再修改体检网卡选择：%w", err)
	}
	defer release()
	available, err := s.adaptersForEdit(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if !slices.ContainsFunc(available, func(a AdapterView) bool { return a.ID == id && a.Operational }) {
			return nil, fmt.Errorf("网卡 %s 当前不可用，请刷新网卡列表", id)
		}
	}
	ids = slices.Clone(ids)
	for _, id := range s.settings.Cached().SelectedAdapterIDs {
		if !slices.ContainsFunc(available, func(a AdapterView) bool { return a.ID == id && a.Operational }) {
			ids = append(ids, id)
		}
	}
	if err := s.settings.UpdateSelectedAdapters(ids); err != nil {
		return nil, err
	}
	return s.settings.ApplyPreferences(available), nil
}

func (s *EngineService) SaveScheduling(mode, strategy string, adapters []AdapterView) ([]AdapterView, error) {
	return s.saveScheduling(context.Background(), mode, strategy, adapters, nil)
}

// ApplyStrategy is the narrow automation operation. It never accepts a link
// list, weights, addresses or a new mode from an external process.
func (s *EngineService) ApplyStrategy(ctx context.Context, strategy string, expected ApprovedPlan) error {
	_, err := s.saveScheduling(ctx, "", strategy, nil, &approvedScheduling{ApprovedPlan: expected})
	return err
}

func (s *EngineService) saveScheduling(parent context.Context, mode, strategy string, adapters []AdapterView, expected *approvedScheduling) ([]AdapterView, error) {
	strategy, err := config.NormalizeStrategy(strategy, false)
	if err != nil {
		return nil, err
	}
	weighted := strategy == "weighted"
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return nil, err
	}
	defer s.releaseLifecycle()
	available, err := s.adaptersForEdit(ctx)
	if err != nil {
		return nil, err
	}
	current, rev := s.settings.Read()
	if expected != nil {
		if !expected.SessionCurrent(s) || current.DisableExternalControl || current.DisableCLIConfigure || rev.Automation != expected.Automation || !rev.SamePlan(expected.Revisions, current.Mode) ||
			!expected.Adapters.Matches(available) {
			return nil, config.ErrPlanChanged
		}
		mode = current.Mode
	}
	if mode != "proxy" && mode != "tun" {
		return nil, fmt.Errorf("不支持的运行模式：%s", mode)
	}
	var persist func() error
	configuring := expected != nil && expected.change != nil
	var approvedPool []AdapterView
	if configuring {
		scope := s.NetworkScope()
		if !expected.scope.Matches(scope) || !rev.SamePlan(expected.Revisions, "tun") {
			return nil, config.ErrPlanChanged
		}
		var next config.Profile
		next, approvedPool, err = scope.Resolve(current, *expected.change, available)
		if err != nil {
			return nil, err
		}
		mode, strategy, weighted = next.Mode, config.EffectiveStrategy(next), next.Weighted
		persist = func() error {
			if !expected.scope.Matches(s.NetworkScope()) {
				return config.ErrPlanChanged
			}
			return s.settings.CommitApprovedNetwork(expected.Revisions, *expected.change)
		}
	} else if expected != nil {
		persist = func() error {
			return s.settings.CommitApprovedStrategy(expected.Revisions, strategy)
		}
	} else {
		ids, weights, err := prepareSelection(current, adapters)
		if err != nil {
			return nil, err
		}
		persist = func() error {
			_, err := s.settings.UpdateHomeStrategy(mode, weighted, ids, weights, strategy)
			return err
		}
	}
	hello := s.client.Hello()
	var status engineStatusResult
	if hello.ProtocolVersion == 0 {
		status.Engine.State = "stopped"
	} else if err := s.client.Request(ctx, "engine.status", nil, &status); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if configuring {
		live := status.Engine.State == "running" || status.Engine.State == "degraded"
		if status.CleanupPending || live != expected.scope.Active {
			return nil, config.ErrPlanChanged
		}
	}
	if status.Engine.State == "stopped" || status.Engine.State == "failed" {
		s.mu.Lock()
		active := s.runtimeBindingEnabled
		s.mu.Unlock()
		if active {
			return nil, fmt.Errorf("聚合核心状态已变化，请等待网络恢复后再修改配置")
		}
		if err := persist(); err != nil {
			return nil, err
		}
		return s.settings.ApplyPreferences(available), nil
	}
	if status.Engine.State != "running" && status.Engine.State != "degraded" {
		return nil, fmt.Errorf("引擎正在切换状态，请稍后重试")
	}
	if mode != current.Mode {
		return nil, fmt.Errorf("切换系统代理或虚拟网卡模式前，请先停止聚合")
	}
	if !slices.Contains(hello.Capabilities, "engine.scheduling") {
		return nil, fmt.Errorf("当前核心不支持运行中修改聚合配置，请更新核心")
	}
	if (strategy == "elastic-throughput" || strategy == "adaptive-throughput" || strategy == "latency-first") && !slices.Contains(hello.SchedulingStrategies, strategy) {
		return nil, fmt.Errorf("当前 Core 不支持所选调度策略，请更新核心或选择轮询")
	}
	s.mu.Lock()
	initial := slices.Clone(s.runtimeBindings)
	selected := s.runtimePool // immutable copy of the last acknowledged scheduler pool
	s.mu.Unlock()
	if configuring {
		selected = approvedPool
	} else if expected != nil {
		// A strategy-only operation must preserve the live order and bindings.
		// Refuse to silently add, remove or rebind a device during a rescan.
		if len(selected) == 0 || !PinAdapterConsent(selected).Matches(poolMembers(available)) {
			return nil, config.ErrPlanChanged
		}
	} else {
		// Never accept an address supplied by the UI.
		selected, err = schedulingAdapters(adapters, available)
		if err != nil {
			return nil, err
		}
	}
	if err := validateLivePool(current, initial, selected); err != nil {
		return nil, err
	}
	err = commitScheduling(ctx, s.client.Request, map[string]any{
		"strategy": strategy, "weighted": weighted, "adapters": engineAdapters(selected),
	}, persist)
	if err != nil {
		return nil, err
	}
	if expected == nil || configuring {
		s.rememberAdditionalRuntimeBindings(selected)
	}
	return s.settings.ApplyPreferences(available), nil
}

func validateLivePool(current config.Profile, bound, selected []AdapterView) error {
	if err := networkplan.ValidateLiveIdentities(routing.Links(bound), routing.Links(selected)); err != nil {
		return err
	}
	for _, rule := range current.Local.Links {
		matches := func(a AdapterView) bool { return a.ID == rule.ID }
		if slices.ContainsFunc(selected, matches) && !slices.ContainsFunc(bound, matches) {
			return fmt.Errorf("新增网卡已设置参与条件或用量上限，请停止后重新启动聚合")
		}
	}
	return nil
}

func commitScheduling(ctx context.Context, request func(context.Context, string, any, any) error, next any, persist func() error) error {
	var previous json.RawMessage
	if err := request(ctx, "engine.scheduling", next, &previous); err != nil {
		return err
	}
	// Persistence failure leaves settings untouched; restore the exact runtime
	// configuration, including bindings no longer enumerated by Windows.
	err := ctx.Err()
	if err == nil {
		err = persist()
	}
	if err != nil {
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var ignored json.RawMessage
		if rollbackErr := request(rollbackCtx, "engine.scheduling", previous, &ignored); rollbackErr != nil {
			return fmt.Errorf("保存失败：%v；恢复运行配置失败：%w", err, rollbackErr)
		}
		return err
	}
	return nil
}

func schedulingAdapters(requested, available []AdapterView) ([]AdapterView, error) {
	byID := make(map[string]AdapterView, len(available))
	for _, adapter := range available {
		byID[adapter.ID] = adapter
	}
	selected := make([]AdapterView, 0, len(requested))
	seen := make(map[string]bool)
	for _, requested := range requested {
		if !requested.Selected {
			continue
		}
		adapter, ok := byID[requested.ID]
		if !ok || !adapter.Operational {
			return nil, fmt.Errorf("网卡 %s 当前不可用，请刷新网卡列表", requested.Name)
		}
		if seen[adapter.ID] {
			return nil, fmt.Errorf("不能重复选择同一网卡")
		}
		seen[adapter.ID] = true
		adapter.Weight = requested.Weight
		adapter.Selected = true
		adapter.Allowed = true
		selected = append(selected, adapter)
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("聚合运行时至少需要保留一张参与网卡")
	}
	if err := adapters.ValidateSources(selected); err != nil {
		return nil, err
	}
	return selected, nil
}
