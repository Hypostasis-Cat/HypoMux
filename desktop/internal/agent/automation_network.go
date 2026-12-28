package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

// The caller can describe a change, never an interface, an access grant,
// arbitrary profile fields or a destination. Reject ambiguous nested maps too.
func parseNetworkEdit(raw json.RawMessage) (control.NetworkEdit, error) {
	var edit control.NetworkEdit
	invalid := control.Failure("invalid", "网络变更字段无效，请核对模式、已授权网卡、权重及调度策略")
	fields, err := jsonobject.Fields(raw)
	if err != nil || len(fields) == 0 || json.Unmarshal(raw, &edit) != nil {
		return edit, invalid
	}
	for name, value := range fields {
		switch name {
		case "mode":
			if edit.Mode != "proxy" && edit.Mode != "tun" {
				return edit, invalid
			}
		case "strategy":
			if !control.ValidSchedulingStrategy(edit.Strategy) {
				return edit, invalid
			}
		case "adapters":
			if len(edit.Adapters) == 0 || len(edit.Adapters) > 64 {
				return edit, invalid
			}
			for i, id := range edit.Adapters {
				if id == "" || slices.Contains(edit.Adapters[:i], id) {
					return edit, invalid
				}
			}
		case "weights":
			if _, err := jsonobject.Fields(value); err != nil || len(edit.Weights) == 0 || len(edit.Weights) > 64 {
				return edit, invalid
			}
			for _, weight := range edit.Weights {
				if weight < config.AdapterWeightMin || weight > config.AdapterWeightMax {
					return edit, invalid
				}
			}
		default:
			return edit, invalid
		}
	}
	return edit, nil
}

func (a *Agent) resolveNetworkEdit(change control.NetworkEdit, inventory []services.AdapterView) (config.NetworkEdit, error) {
	ids := make(map[string]string)
	for _, row := range inventory {
		if row.Allowed && row.Usable() {
			ids[a.linkID(row.ID)] = row.ID
		}
	}
	edit := config.NetworkEdit{Mode: change.Mode, Strategy: change.Strategy, Weights: map[string]int{}}
	invalid := control.Failure("invalid", "请使用本次 adapters list 中已授权且在线的匿名网卡 ID。授权需在桌面完成")
	for _, id := range change.Adapters {
		if ids[id] == "" {
			return edit, invalid
		}
		edit.Selected = append(edit.Selected, ids[id])
	}
	for id, w := range change.Weights {
		if ids[id] == "" {
			return edit, invalid
		}
		edit.Weights[ids[id]] = w
	}
	return edit, nil
}

func (a *Agent) savedNetwork(p config.Profile) control.NetworkPlan {
	plan := control.NetworkPlan{Mode: p.Mode, Strategy: config.EffectiveStrategy(p), Adapters: []control.NetworkMember{}}
	for _, id := range p.SelectedAdapterIDs {
		weight := p.AdapterWeights[id]
		if weight == 0 {
			weight = 1
		}
		plan.Adapters = append(plan.Adapters, control.NetworkMember{ID: a.linkID(id), Weight: weight})
	}
	return plan
}

func (a *Agent) networkSettings() control.NetworkSettings {
	p, rev := a.Settings.Read()
	scope := a.Engine.NetworkScope()
	s := a.State().Snapshot
	result := control.NetworkSettings{Saved: a.savedNetwork(p), State: "saved"}
	if scope.Busy || s.Stale || s.CleanupPending || s.Phase == "starting" || s.Phase == "stopping" ||
		scope.Active != activeSample(s) || !a.Settings.Revisions().SamePlan(rev, "tun") {
		result.State = "unknown"
		return result
	}
	if !scope.Active {
		return result
	}
	live := control.NetworkPlan{Mode: scope.Mode, Strategy: s.Strategy, Adapters: []control.NetworkMember{}}
	weights := make(map[string]int)
	for _, member := range scope.Members {
		id := a.linkID(member.ID)
		weight := max(1, member.Weight)
		weights[id] = weight
		live.Adapters = append(live.Adapters, control.NetworkMember{ID: id, Weight: weight})
	}
	result.Active = &live
	result.State = "applied"
	if live.Mode != result.Saved.Mode {
		result.State = "restart_required"
	} else if live.Strategy != result.Saved.Strategy ||
		len(live.Adapters) != len(result.Saved.Adapters) || slices.ContainsFunc(result.Saved.Adapters, func(row control.NetworkMember) bool { return weights[row.ID] != row.Weight }) {
		result.State = "partial"
	}
	return result
}

func describeNetworkChange(p config.Profile, rows []services.AdapterView, result control.NetworkChange) string {
	names := make(map[string]string)
	for _, row := range rows {
		names[row.ID] = row.Name
	}
	var next []string
	for _, id := range p.SelectedAdapterIDs {
		name, found := names[id]
		if !found {
			name = "已选离线网卡"
		}
		next = append(next, fmt.Sprintf("%q × %d", name, max(1, p.AdapterWeights[id])))
	}
	if len(next) == 0 {
		next = []string{"无"}
	}
	return fmt.Sprintf("修改聚合配置\n模式 %s → %s，调度 %s → %s\n变更后的网卡及权重 %s\n%s",
		result.Before.Mode, result.After.Mode, result.Before.Strategy, result.After.Strategy, strings.Join(next, "、"), result.Hint)
}

func (a *Agent) configureNetwork(ctx context.Context, peer control.Peer, r control.Request) (any, error) {
	if r.AgentID != a.router.id {
		return nil, control.Failure("stale", "后台已更换，请重新获取网卡列表")
	}
	var raw json.RawMessage
	var dry bool
	if err := params(r, &raw, &dry); err != nil {
		return nil, err
	}
	change, err := parseNetworkEdit(raw)
	if err != nil {
		return nil, err
	}
	if op, ok, err := a.operations.Lookup(peer.Role, r); ok {
		return projectOperation(peer.Role, op), err
	}

	current, rev := a.Settings.Read()
	inventory, err := a.approvalInventory()
	if err != nil {
		return nil, control.Failure("stale", "无法核对网卡，请刷新后重试")
	}
	edit, err := a.resolveNetworkEdit(change, inventory)
	if err != nil {
		return nil, err
	}
	scope := a.Engine.NetworkScope()
	snap := a.State().Snapshot
	if scope.Busy || snap.Stale || snap.CleanupPending || scope.Active != activeSample(snap) ||
		snap.Phase == "starting" || snap.Phase == "stopping" || !a.Settings.Revisions().SamePlan(rev, "tun") {
		return nil, control.Failure("busy", "网络正在切换或采样已过期，请先查询 status")
	}
	next, _, err := scope.Resolve(current, edit, inventory)
	restart := errors.Is(err, services.ErrStopBeforeEdit)
	if errors.Is(err, config.ErrInvalidNetworkEdit) {
		return nil, control.Failure("invalid", "请核对已选网卡、源地址和权重。权重只可用于变更后仍参与聚合的网卡")
	}
	if err != nil && !restart {
		return nil, operationFailure(err)
	}
	result := control.NetworkChange{Before: a.savedNetwork(current), After: a.savedNetwork(next), State: "preview",
		RequiresApproval: true, ExistingConnections: "none", Hint: "仅保存供下次启动使用，不启动聚合"}
	if scope.Active {
		result.ExistingConnections = "retained"
		result.Connections = snap.Connections
		result.Hint = fmt.Sprintf("影响后续新连接，保留现有 %d 个连接", snap.Connections)
	}
	if len(edit.Weights) > 0 && result.After.Strategy != "weighted" {
		result.Hint += "。权重已指定，切换至 weighted 后才按权重分配"
	}
	if restart {
		result.RestartRequired = true
		result.ExistingConnections = "requires_stop"
		result.Hint = fmt.Sprintf("请先停止聚合，再提交变更并重新启动。停止将断开现有 %d 个连接", result.Connections)
	}
	if dry {
		return result, nil
	}
	if restart {
		return nil, control.Failure("conflict", result.Hint)
	}
	message := describeNetworkChange(next, inventory, result)
	op, err := a.withApproval(ctx, peer, message, rev, current.Mode, r.Method, func(plan services.ApprovedPlan) (control.Operation, error) {
		if !plan.Adapters.Matches(inventory) || !a.Settings.Revisions().SamePlan(rev, "tun") || !scope.Matches(a.Engine.NetworkScope()) {
			return control.Operation{}, control.Failure("stale", "网卡、设置或会话已更改，请重新预览")
		}
		return a.operations.Submit(peer.Role, r, func(ctx context.Context) (any, error) {
			if err := a.Engine.ApplyNetwork(ctx, edit, plan, scope); err != nil {
				return nil, operationFailure(err)
			}
			a.publishScheduling()
			result.State = "saved"
			if scope.Active {
				result.State = "applied"
			}
			return result, nil
		})
	})
	return projectOperation(peer.Role, op), err
}
