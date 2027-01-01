package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func external(role control.Role) bool { return role == control.CLI || role == control.MCP }

func operationFailure(err error) error {
	if errors.Is(err, config.ErrPlanChanged) || errors.Is(err, config.ErrProfileChanged) {
		return control.Failure("stale", "操作期间网卡、配置或会话已改变，请重新确认")
	}
	return err
}

type status = control.AutomationStatus
type link = control.AutomationLink

func publicStatus(s services.EngineSnapshot) status {
	valid := activeSample(s) && s.RateValid
	result := status{
		CleanupPending: s.CleanupPending, Phase: s.Phase, Mode: s.Mode, Strategy: s.Strategy,
		Connected: s.CoreConnected, Stale: s.Stale, SampleValid: &valid,
		Connections: s.Connections, SessionBytes: s.SessionBytes, SampledAt: s.SampledAt,
	}
	if valid {
		result.Download, result.Upload = s.DownloadBPS, s.UploadBPS
	}
	return result
}

func publicView(view observe.View) status {
	result := publicStatus(view.Snapshot)
	result.Sequence = view.Sequence
	return result
}

func (a *Agent) linkID(id string) string {
	return a.alias("link", id)
}

func (a *Agent) alias(kind, id string) string {
	key := kind + "\x00" + id
	if value, ok := a.linkIDs.Load(key); ok {
		return value.(string)
	}
	value, _ := a.linkIDs.LoadOrStore(key, kind+"-"+control.NewID()[:16])
	return value.(string)
}

func projectOperation(role control.Role, op control.Operation) control.Operation {
	if external(role) && op.Error != nil {
		// Internal failures can include native paths or link names. The
		// interactive client may inspect the original error via its own view.
		op.Error = control.Failure(op.Error.Code, "操作未完成，请在 HypoMux 中查看详情")
		if op.Error.Code == "cleanup" {
			op.Error.Message = "网络清理未完成，请重试停止并在 HypoMux 中查看详情"
		}
	}
	return op
}

func (a *Agent) revokeApproval() {
	a.approvalMu.Lock()
	defer a.approvalMu.Unlock()
	if a.cancelProbe != nil {
		a.cancelProbe()
	}
	if a.cancelNATProbe != nil {
		a.cancelNATProbe()
	}
	if a.cancelApproval != nil {
		a.cancelApproval()
	}
}

type submission func() (control.Operation, error)

// Serialise the approval decision with submission, never the OS prompt or
// the operation itself. A local action supersedes any outstanding prompt.
func (a *Agent) localCommand(ctx context.Context, submit submission) (control.Operation, error) {
	a.approvalMu.Lock()
	defer a.approvalMu.Unlock()
	if a.draining.Load() {
		return control.Operation{}, control.Failure("busy", "正在清理网络，请稍候")
	}
	if err := ctx.Err(); err != nil {
		return control.Operation{}, err
	}
	if a.cancelApproval != nil {
		a.cancelApproval()
	}
	return submit()
}

func (a *Agent) withApproval(ctx context.Context, p control.Peer, action string, expected config.Revisions, mode, method string, submit func(services.ApprovedPlan) (control.Operation, error)) (control.Operation, error) {
	if a.host.Approve == nil {
		return control.Operation{}, control.Failure("approval_required", "没有可用的确认界面")
	}
	a.approvalMu.Lock()
	if a.cancelApproval != nil {
		a.approvalMu.Unlock()
		return control.Operation{}, control.Failure("busy", "已有外部请求等待确认")
	}
	prefs, rev := a.Settings.ObserveWithRevisions()
	if prefs.DisableExternalControl || cliDisabled(prefs.CLIRestrictions, method) || rev.Automation != expected.Automation || a.draining.Load() || ctx.Err() != nil {
		a.approvalMu.Unlock()
		return control.Operation{}, control.Failure("denied", "外部控制不可用")
	}
	wait, cancel := context.WithTimeout(ctx, 45*time.Second)
	a.cancelApproval = cancel
	a.approvalMu.Unlock()
	defer func() {
		cancel()
		a.approvalMu.Lock()
		a.cancelApproval = nil
		a.approvalMu.Unlock()
	}()

	// A stop must remain possible if enumeration fails or a link disappears.
	// Never hold approvalMu during either OS scan: local stop can supersede us.
	plan := services.ApprovedPlan{Revisions: expected}
	if method == "network.start" || method == "network.stop" || method == "scheduling.set" {
		sharing, clients := plan.PinSession(a.Engine, method == "network.stop")
		if method == "network.stop" && a.sharingOperationActive() {
			return control.Operation{}, control.Failure("busy", "热点正在切换，请稍后核对热点状态")
		}
		if sharing {
			if prefs.DisableCLIHotspot {
				return control.Operation{}, control.Failure("forbidden", "停止聚合也会停止热点。热点操作已禁用，请先在桌面端停止热点")
			}
			action += fmt.Sprintf("。同时停止当前热点或取消其恢复，断开已接入的 %d 台设备", clients)
		}
	}
	if method == "network.start" && mode == "tun" {
		if err := plan.PinRemotePlan(a.Settings); err != nil {
			return control.Operation{}, operationFailure(err)
		}
	}
	usesAdapters := method != "network.stop" && method != "sharing.stop"
	if usesAdapters {
		inventory, err := a.approvalInventory()
		if err != nil {
			return control.Operation{}, control.Failure("stale", "无法核对网卡，请刷新后重新申请")
		}
		plan.Adapters = services.PinAdapterConsent(inventory)
		var pool, exits []string
		for _, link := range inventory {
			if link.Selected {
				name := fmt.Sprintf("%q", link.Name)
				if method == "network.configure" {
					name += fmt.Sprintf(" × %d", max(1, link.Weight))
				}
				pool = append(pool, name)
			} else if link.Allowed {
				exits = append(exits, fmt.Sprintf("%q", link.Name))
			}
		}
		if len(pool) == 0 {
			pool = []string{"无"}
		}
		action += "\n当前聚合网卡：" + strings.Join(pool, "、")
		if len(exits) != 0 {
			action += "\n其他允许出口：" + strings.Join(exits, "、")
		}
	}
	if wait.Err() != nil || a.draining.Load() {
		return control.Operation{}, control.Failure("denied", "请求已取消或确认已过期")
	}
	text := fmt.Sprintf("来源 %s · PID %d\n\n%s\n\n仅允许本次操作？", p.Role, p.PID, action)
	approved := a.host.Approve(wait, text)
	unchanged := true
	if usesAdapters && approved && wait.Err() == nil {
		inventory, err := a.approvalInventory()
		unchanged = err == nil && plan.Adapters.Matches(inventory) && plan.RemotePlanCurrent(a.Settings)
	}

	a.approvalMu.Lock()
	defer a.approvalMu.Unlock()
	if !approved || wait.Err() != nil || a.draining.Load() {
		return control.Operation{}, control.Failure("denied", "用户未批准此次操作或确认已过期")
	}
	current := a.Settings.Revisions()
	if !unchanged || !plan.SessionCurrent(a.Engine) || method == "network.stop" && a.sharingOperationActive() {
		return control.Operation{}, control.Failure("stale", "确认期间网卡、配对计划或网络会话已改变，请重新申请")
	}
	if current.Automation != expected.Automation || !current.SamePlan(expected, mode) {
		return control.Operation{}, control.Failure("stale", "确认期间设置已改变，请重新查询后再试")
	}
	return submit(plan)
}

func (a *Agent) sharingOperationActive() bool {
	op := a.operations.Current()
	return op.State == "running" && (op.Method == "sharing.start" || op.Method == "sharing.stop")
}

func (a *Agent) registerAutomation() {
	on := a.router.register
	a.registerObservations()
	a.registerDiagnostics()
	a.registerNetworkTools()
	a.registerUtilities()
	on("scheduling.set", func(ctx context.Context, p control.Peer, r control.Request) (any, error) {
		var strategy string
		var preview bool
		if err := params(r, &strategy, &preview); err != nil {
			return nil, err
		}
		if !control.ValidSchedulingStrategy(strategy) {
			return nil, control.Failure("invalid", "不支持的调度策略")
		}
		settings, revision := a.Settings.ObserveWithRevisions()
		if preview {
			snap, scope := a.State().Snapshot, a.Engine.NetworkScope()
			if scope.Busy || snap.Stale || snap.CleanupPending || scope.Active != activeSample(snap) || snap.Phase == "starting" || snap.Phase == "stopping" {
				return nil, control.Failure("busy", "网络正在切换或采样已过期，请先查询 status")
			}
			current, effect := settings.Strategy, "none"
			if scope.Active {
				current, effect = snap.Strategy, "retained"
			}
			return map[string]any{"strategy": strategy, "current": current, "requires_approval": true, "existing_connections": effect}, nil
		}
		if r.AgentID != a.router.id {
			return nil, control.Failure("stale", "后台已更换，请重新查询")
		}
		if prior, ok, err := a.operations.Lookup(p.Role, r); ok {
			return projectOperation(p.Role, prior), err
		}
		op, err := a.withApproval(ctx, p, "将新聚合连接的调度策略改为 "+strategy, revision, settings.Mode, r.Method, func(plan services.ApprovedPlan) (control.Operation, error) {
			return a.operations.Submit(p.Role, r, func(ctx context.Context) (any, error) {
				if err := a.Engine.ApplyStrategy(ctx, strategy, plan); err != nil {
					return nil, operationFailure(err)
				}
				a.publishScheduling()
				return map[string]string{"strategy": strategy}, nil
			})
		})
		return projectOperation(p.Role, op), err
	}, control.CLI)
}
