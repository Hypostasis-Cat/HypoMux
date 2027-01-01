package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

// Never forward native check details, destinations, file paths, configuration,
// or confirmation IDs. Only known codes have public explanations.
var diagnosticHints = map[string]string{
	"source_binding":    "检查网卡的出站连接和本机防火墙",
	"gateway":           "检查网卡能否通过默认网关访问外网",
	"dns":               "检查网卡 DNS 设置",
	"metric":            "检查网卡路由优先级",
	"ipv4_connectivity": "IPv4 探测未通过，请检查此网卡的 IPv4 出口",
	"ipv6_connectivity": "IPv6 探测未通过，请检查此网卡的 IPv6 出口",
	"environment":       "体检期间网卡发生变化，请重新体检",
}
var preflightHints = map[string]string{
	"no_adapter":                   "在桌面选择至少一张有可用地址的网卡",
	"duplicate_source_ip":          "选择源地址不同的网卡",
	"default_outbound_unavailable": "在桌面核对全局默认出口",
	"network_plan_invalid":         "检查分流规则、网关授权和 DNS 出口",
	"engine_missing":               "用完整安装包修复聚合核心",
	"sing_box_missing":             "用完整安装包修复 TUN 组件",
	"elevated_ui_host":             "后台处于管理员兼容模式",
	"privilege_broker_unavailable": "检查高权限核心服务是否可用",
	"stale_hypomux_tun":            "发现残留的 HypoMux TUN，请核对当前路由",
	"foreign_tun":                  "检查其他虚拟隧道是否与 TUN 路由重叠",
	"route_scan_failed":            "部分路由检查未完成，请在桌面重新预检",
	"foreign_network_risk":         "检查其他虚拟网络或共享环境",
	"wfp_compatibility":            "严格路由不可用，请检查桌面中的 WFP 兼容状态",
	"shared_lan_gateway":           "多张网卡可能共用出口，请确认线路相互独立",
	"force_start":                  "已跳过联网验证，请单独确认网络可用性",
}

func (a *Agent) diagnosticSummary(s services.DiagnosticSnapshot) control.DiagnosticSummary {
	out := control.DiagnosticSummary{
		State: s.State, StartedAt: s.StartedAt, CompletedAt: s.CompletedAt,
		Total: s.Total, Completed: s.Completed, Results: []control.DiagnosticLink{},
	}
	switch s.State {
	case "idle":
		out.Hint = "暂无体检记录，可运行 hypomux-cli diagnose"
	case "running":
		out.Hint = "体检进行中，可用 hypomux-cli diagnose --latest 查询"
	case "cancelled":
		out.Hint = "体检已取消，结果可能不完整"
	case "error":
		out.Hint = "体检失败，请在 HypoMux 中检查网卡后重试"
	case "completed":
		out.Hint = "仅验证指定目标。ICMP 未响应不代表断网，结果不证明聚合转发生效"
	default:
		out.State = "error"
		out.Hint = "无法识别体检状态，请在桌面重新体检"
	}
	for _, r := range s.Results {
		row := control.DiagnosticLink{ID: a.linkID(r.AdapterID), Status: "unverified", BoundTCPOK: r.BoundTCPOK, Issues: []control.Finding{}}
		switch r.Status {
		case "available", "limited":
			row.Status = r.Status
		}
		if r.Sent > 0 && r.LossRate >= 0 && r.LossRate <= 100 {
			row.LossRate = &r.LossRate
		}
		if r.Received > 0 {
			if r.AvgLatencyMS >= 0 {
				row.AvgLatencyMS = &r.AvgLatencyMS
			}
			if r.JitterMS >= 0 {
				row.JitterMS = &r.JitterMS
			}
		}
		for _, c := range r.Checks {
			if hint, ok := diagnosticHints[c.Key]; ok && c.Level == "warn" {
				row.Issues = append(row.Issues, control.Finding{Code: c.Key, Level: "warning", Hint: hint})
			}
		}
		out.Results = append(out.Results, row)
	}
	return out
}

func (a *Agent) preflightSummary(s services.TunPreflightSnapshot) control.PreflightSummary {
	out := control.PreflightSummary{
		Available: !s.CheckedAt.IsZero(), Ready: s.Ready, CheckedAt: s.CheckedAt,
		EngineAvailable: s.EngineAvailable, SingBoxAvailable: s.SingBoxAvailable,
		StrictRouteRequested: s.StrictRouteRequested, EffectiveStrictRoute: s.EffectiveStrictRoute,
		Selected: []string{}, Issues: []control.Finding{},
	}
	for _, id := range s.SelectedAdapterIDs {
		out.Selected = append(out.Selected, a.linkID(id))
	}
	for _, issue := range s.Issues {
		code, level := issue.Code, issue.Level
		hint, known := preflightHints[code]
		if !known {
			code, hint = "other", "请在桌面查看其他预检项目"
		}
		if level != "blocker" && level != "warning" && level != "info" {
			level = "warning"
		}
		out.Issues = append(out.Issues, control.Finding{Code: code, Level: level, Hint: hint})
	}
	return out
}

func (a *Agent) supportReport() control.SupportReport {
	inventory, err := a.Adapters.List()
	view := a.State()
	latest := a.cliPreflight.Latest()
	if ui := a.Engine.PreflightService().Latest(); ui.CheckedAt.After(latest.CheckedAt) {
		latest = ui
	}
	result := control.SupportReport{
		Version: agentVersion(view.Snapshot), Status: cliView(view), Adapters: a.linksFor(view.Snapshot, inventory, err == nil, true),
		Diagnostics: a.diagnosticSummary(a.diagnostics.Latest()), Preflight: a.preflightSummary(latest), Issues: []control.Finding{},
	}
	result.Status.SessionID = ""
	warn := func(code, hint string) {
		result.Issues = append(result.Issues, control.Finding{Code: code, Level: "warning", Hint: hint})
	}
	s := result.Status
	if err != nil {
		warn("inventory_unavailable", "网卡扫描失败，仅提供后台采样和已选网卡")
	}
	if s.CleanupPending {
		warn("cleanup", "网络恢复尚未完成，请重试停止聚合")
	}
	if s.Stale {
		warn("stale", "后台采样已过期，请重新查询状态")
	}
	if s.Phase == "failed" || s.Phase == "degraded" {
		warn(s.Phase, "请在 HypoMux 中检查网络状态并运行体检")
	}
	if s.Connectivity == "unverified" {
		warn("connectivity_unverified", "TUN 已启动，外部联网探测未通过，请核对实际访问")
	}
	if s.Connectivity == "skipped" {
		warn("connectivity_skipped", "本次启动跳过了联网探测")
	}
	if s.IPv4OnlyFallback {
		warn("ipv4_only", "TUN 已回退至仅 IPv4")
	}
	selected := 0
	for _, row := range result.Adapters {
		if row.Selected {
			selected++
			if issue, ok := selectedLinkFinding(row, activeSample(view.Snapshot)); ok {
				result.Issues = append(result.Issues, issue)
			}
		}
	}
	if err == nil && selected == 0 {
		warn("no_adapter", "请先在桌面选择参与聚合的网卡")
	}
	return result
}

// A single zero rate is never evidence of a fault. A missing observation
// cannot establish pool membership, and an absent scan cannot prove offline.
func selectedLinkFinding(row link, active bool) (control.Finding, bool) {
	f := control.Finding{LinkID: row.ID, Level: "warning"}
	switch {
	case row.Online != nil && !*row.Online:
		f.Code, f.Hint = "link_offline", "已选网卡当前不可用，请检查连接和地址"
	case !active:
		return f, false
	case row.SampledAt.IsZero():
		f.Code, f.Level, f.Hint = "link_unobserved", "info", "暂无此网卡的运行采样，请核对 config show 和后续采样"
	case row.Participating != nil && !*row.Participating:
		f.Code, f.Hint = "link_not_participating", "已选网卡当前未加入聚合池，请用 config show 核对生效配置"
	case row.Health == "cooldown":
		f.Code, f.Hint = "link_cooldown", "网卡处于冷却期，请核对最近体检和后续恢复情况"
	case row.SampleValid != nil && !*row.SampleValid:
		f.Code, f.Level, f.Hint = "link_no_rate", "info", "暂缺有效速率，请在实际传输时观察后续采样"
	default:
		return f, false
	}
	return f, true
}

func (a *Agent) registerDiagnostics() {
	on := a.router.register
	on("report", get(a.supportReport), control.CLI)
	on("diagnostics.summary", get(func() control.DiagnosticSummary { return a.diagnosticSummary(a.diagnostics.Latest()) }), control.CLI)
	on("diagnostics.probe", boundedWait(1, a.runProbe), control.CLI)
	on("tun.check", boundedWait(1, func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
		if err := params(r); err != nil {
			return nil, err
		}
		if r.AgentID != a.router.id {
			return nil, control.Failure("stale", "请重新查询后台状态")
		}
		// Keep the desktop's one-use confirmation and startup cache intact.
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		check, err := a.cliPreflight.PreflightContext(ctx, nil)
		if err != nil {
			return nil, operationFailure(err)
		}
		return a.preflightSummary(check), nil
	}), control.CLI)
}

// Probes use the desktop's fixed targets. The optional IDs must be anonymous
// members of the current selection. Raw adapter IDs and destinations are invalid.
func (a *Agent) runProbe(ctx context.Context, p control.Peer, r control.Request) (any, error) {
	if r.AgentID != a.router.id {
		return nil, control.Failure("stale", "请重新获取网卡列表")
	}
	var requested []string
	if len(r.Params) > 0 {
		if err := params(r, &requested); err != nil {
			return nil, err
		}
		if len(requested) == 0 || len(requested) > 64 {
			return nil, control.Failure("invalid", "请指定 1 至 64 张已选网卡")
		}
	}
	if a.diagnostics.Latest().State == "running" {
		return nil, control.Failure("busy", "已有体检在运行，请查询 diagnose --latest")
	}
	prefs, rev := a.Settings.ObserveWithRevisions()
	inventory, err := a.approvalInventory()
	if err != nil {
		return nil, control.Failure("stale", "无法核对网卡，请刷新后重试")
	}
	wanted := make(map[string]bool, len(requested))
	for _, id := range requested {
		if id == "" || wanted[id] {
			return nil, control.Failure("invalid", "不能指定空白或重复网卡")
		}
		wanted[id] = true
	}
	var ids, names []string
	for _, row := range inventory {
		if row.Selected && row.Usable() && (len(requested) == 0 || wanted[a.linkID(row.ID)]) {
			ids = append(ids, row.ID)
			names = append(names, fmt.Sprintf("%q", row.Name))
		}
	}
	if len(ids) == 0 || (len(requested) > 0 && len(ids) != len(requested)) {
		return nil, control.Failure("invalid", "请先用 adapters list 检查已选且在线的网卡")
	}
	action := "网络体检将通过以下网卡向预设目标发送 ICMP 和 TCP/TLS 探测：" + strings.Join(names, "、")
	var plan services.ApprovedPlan
	probe, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	_, err = a.withApproval(ctx, p, action, rev, prefs.Mode, r.Method, func(approved services.ApprovedPlan) (control.Operation, error) {
		if !approved.Adapters.Matches(inventory) {
			return control.Operation{}, config.ErrPlanChanged
		}
		// withApproval holds approvalMu here. Release it before any probe I/O.
		plan = approved
		a.cancelProbe = cancel
		return control.Operation{}, nil
	})
	if err != nil {
		return nil, operationFailure(err)
	}
	defer func() {
		a.approvalMu.Lock()
		a.cancelProbe = nil
		a.approvalMu.Unlock()
	}()
	result, err := a.diagnostics.RunApproved(probe, ids, plan)
	if errors.Is(err, services.ErrDiagnosticsBusy) {
		return nil, control.Failure("busy", "已有体检在运行，请查询 diagnose --latest")
	}
	if err != nil {
		return nil, operationFailure(err)
	}
	if result.State == "cancelled" {
		return nil, control.Failure("canceled", "体检已取消，请用 diagnose --latest 核对")
	}
	return a.diagnosticSummary(result), nil
}
