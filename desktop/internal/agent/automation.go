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
		return control.Failure("stale", "操作期间网卡或配置已改变，请重新确认")
	}
	return err
}

// Public data is projected, never derived by trying to redact serialized
// desktop responses. In particular do not disclose endpoints, command lines,
// subscription URLs, IPs, connection targets or hotspot credentials.
type status struct {
	CleanupPending bool      `json:"cleanup_pending,omitempty"`
	Sequence       uint64    `json:"sequence,omitempty,string"`
	Phase          string    `json:"phase"`
	Mode           string    `json:"mode"`
	Strategy       string    `json:"strategy"`
	Connected      bool      `json:"core_connected"`
	Stale          bool      `json:"stale"`
	Download       float64   `json:"download_bps"`
	Upload         float64   `json:"upload_bps"`
	Connections    int       `json:"connections"`
	SessionBytes   int64     `json:"session_bytes,string"`
	SampledAt      time.Time `json:"sampled_at"`
}

func publicStatus(s services.EngineSnapshot) status {
	return status{CleanupPending: s.CleanupPending, Phase: s.Phase, Mode: s.Mode, Strategy: s.Strategy, Connected: s.CoreConnected, Stale: s.Stale, Download: s.DownloadBPS, Upload: s.UploadBPS, Connections: s.Connections, SessionBytes: s.SessionBytes, SampledAt: s.SampledAt}
}

func publicView(view observe.View) status {
	result := publicStatus(view.Snapshot)
	result.Sequence = view.Sequence
	return result
}

type link struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	Allowed     bool    `json:"allowed"`
	Selected    bool    `json:"selected"`
	Weight      int     `json:"weight"`
	Download    float64 `json:"download_bps"`
	Upload      float64 `json:"upload_bps"`
	Connections int     `json:"connections"`
}

func (a *Agent) publicLinks() ([]link, error) {
	adapters, err := a.Adapters.List()
	if err != nil {
		return nil, err
	}
	current := a.State().Snapshot
	result := make([]link, 0, len(adapters))
	for _, adapter := range adapters {
		l := link{ID: a.linkID(adapter.ID), Kind: adapter.Kind, Allowed: adapter.Allowed, Selected: adapter.Selected, Weight: adapter.Weight}
		for _, runtime := range current.Adapters {
			if runtime.ID == adapter.ID {
				l.Download = runtime.DownloadBPS
				l.Upload = runtime.UploadBPS
				l.Connections = runtime.Connections
				break
			}
		}
		result = append(result, l)
	}
	return result, nil
}

func (a *Agent) linkID(id string) string {
	if value, ok := a.linkIDs.Load(id); ok {
		return value.(string)
	}
	value, _ := a.linkIDs.LoadOrStore(id, "link-"+control.NewID()[:16])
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
	if disabled, rev := a.Settings.AutomationState(); disabled || rev != expected.Automation || a.draining.Load() || ctx.Err() != nil {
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
	if method == "network.start" && mode == "tun" {
		if err := plan.PinRemotePlan(a.Settings); err != nil {
			return control.Operation{}, operationFailure(err)
		}
	}
	usesAdapters := method != "network.stop"
	if usesAdapters {
		inventory, err := a.approvalInventory()
		if err != nil {
			return control.Operation{}, control.Failure("stale", "无法核对网卡，请刷新后重新申请")
		}
		plan.Adapters = services.PinAdapterConsent(inventory)
		var pool, exits []string
		for _, link := range inventory {
			if link.Selected {
				pool = append(pool, fmt.Sprintf("%q", link.Name))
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
	if !unchanged {
		return control.Operation{}, control.Failure("stale", "确认期间网卡或配对计划已改变或不可用，请重新申请")
	}
	if current.Automation != expected.Automation || !current.SamePlan(expected, mode) {
		return control.Operation{}, control.Failure("stale", "确认期间设置已改变，请重新查询后再试")
	}
	return submit(plan)
}

func (a *Agent) registerAutomation() {
	on := a.router.register
	on("status", get(func() status { return publicView(a.State()) }), control.CLI, control.MCP)
	// Reserve transport capacity for lifecycle requests even with many CLI
	// observers. Clients see only the latest public projection, never history.
	on("status.wait", boundedWait(16, func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
		if r.AgentID != a.router.id {
			return nil, control.Failure("stale", "后台已更换，请重新查询")
		}
		var since uint64
		if err := params(r, &since); err != nil {
			return nil, err
		}
		wait, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return publicView(a.project(a.state.Wait(wait, since))), nil
	}), control.CLI)
	on("links", zero(a.publicLinks), control.CLI, control.MCP)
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
			return map[string]any{"strategy": strategy, "current": a.State().Snapshot.Strategy, "requires_approval": true, "existing_connections": "retained"}, nil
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
