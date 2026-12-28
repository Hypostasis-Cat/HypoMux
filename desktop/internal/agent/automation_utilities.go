package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func (a *Agent) registerUtilities() {
	on := a.router.register
	on("sharing.summary", get(func() control.HotspotSummary { return hotspotSummary(a.Engine.HotspotStatus()) }), control.CLI)
	on("sharing.start", a.changeHotspot, control.CLI)
	on("sharing.stop", a.changeHotspot, control.CLI)
	on("nat.summary", get(func() control.NATSummary { return a.natSummary(a.diagnostics.NATLatest()) }), control.CLI)
	on("nat.probe", boundedWait(1, a.runNATProbe), control.CLI)
	on("nat.firewall.summary", get(func() control.NATFirewallSummary {
		state := a.diagnostics.NATFirewallState()
		return control.NATFirewallSummary{Supported: state.Supported, Enabled: state.Enabled, Allowed: state.Allowed}
	}), control.CLI)
	on("wfp.summary", boundedWait(1, get(func() control.WFPSummary {
		supported, ready := services.WFPAvailability()
		failed, _ := a.Settings.RememberedWFPCompatibilityFailure()
		return control.WFPSummary{Supported: supported, EngineAvailable: ready, StrictRoute: a.Settings.Observation().StrictRoute,
			RememberedFailure: failed, CheckedAt: time.Now().UTC()}
	})), control.CLI)
}

func hotspotSummary(status services.HotspotStatus) control.HotspotSummary {
	v := control.HotspotSummary{State: status.State, Ready: status.Ready, CleanupComplete: status.CleanupComplete}
	switch status.State {
	case "running":
		v.SharingVerified = status.SharingVerified
		v.GatewayReady = status.GatewayAddress != ""
		if v.SharingVerified {
			v.SharingCheck = "verified"
		} else if slices.Contains([]string{"unobserved", "transitional", "query_error"}, status.SharingCheck) {
			v.SharingCheck = status.SharingCheck
		}
		v.Clients = max(0, status.Clients)
		if status.Band == "auto" || status.Band == "5" || status.Band == "2.4" {
			v.Band = status.Band
		}
	case "stopped":
		// No worker means there is no HypoMux sharing session to clean up.
		v.CleanupComplete = v.CleanupComplete || status.SessionID == ""
	case "starting", "stopping", "failed":
	default:
		v.State = "unknown"
	}
	return v
}

func (a *Agent) natSummary(r services.NATDetectionResult) control.NATSummary {
	allow := func(s string, choices ...string) string {
		if s == "" || slices.Contains(choices, s) {
			return s
		}
		return "unknown"
	}
	out := control.NATSummary{
		State:    allow(r.State, "idle", "running", "completed", "cancelled", "inconclusive"),
		Attempts: []string{}, DurationMS: max(0, r.DurationMS),
		StartedAt: r.StartedAt, CompletedAt: r.CompletedAt,
	}
	if out.State == "" {
		out.State = "unknown"
	}
	if r.AdapterID != "" {
		out.Adapter = a.linkID(r.AdapterID)
	}
	if out.State != "completed" && out.State != "inconclusive" {
		return out
	}
	out.NATType = allow(r.NATType, "direct", "full_cone", "restricted_cone", "port_restricted_cone", "symmetric", "inconclusive")
	observed := r.PublicEndpoint != ""
	out.MappingObserved = &observed
	out.FirewallLimited = r.HostFirewallLimited
	out.Mapping, out.Filtering = control.NATBehaviorCode(r.MappingBehavior), control.NATBehaviorCode(r.FilteringBehavior)
	for _, attempt := range r.Attempts {
		out.Attempts = append(out.Attempts, control.NATAttemptCode(attempt.Code))
	}
	return out
}

func (a *Agent) runNATProbe(ctx context.Context, p control.Peer, r control.Request) (any, error) {
	var id string
	if err := params(r, &id); err != nil {
		return nil, err
	}
	if r.AgentID != a.router.id {
		return nil, control.Failure("stale", "请重新获取网卡列表")
	}
	if len(id) == 0 || len(id) > 96 {
		return nil, control.Failure("invalid", "请指定 adapters list 返回的匿名网卡 ID")
	}
	if a.diagnostics.NATLatest().State == "running" {
		return nil, control.Failure("busy", "已有 NAT 检测在进行，请查询 nat status")
	}
	scope := a.Engine.NetworkScope()
	if scope.Active || scope.Busy || a.waitingNetwork.Load() {
		return nil, control.Failure("conflict", "请先停止聚合并完成网络恢复，再进行 NAT 检测")
	}
	prefs, rev := a.Settings.ObserveWithRevisions()
	inventory, err := a.approvalInventory()
	if err != nil {
		return nil, control.Failure("stale", "无法核对网卡，请刷新后重试")
	}
	var target services.AdapterView
	for _, row := range inventory {
		if row.Selected && row.Operational && row.Address != "" && a.linkID(row.ID) == id {
			target = row
			break
		}
	}
	if target.ID == "" {
		return nil, control.Failure("invalid", "请指定一张已选且具有 IPv4 地址的在线网卡，ID 来自 adapters list")
	}
	message := fmt.Sprintf("使用网卡 %q 向内置 STUN 服务器发送 UDP 数据包，检测 IPv4 NAT 类型。服务器会看到公网地址。不会修改防火墙。", target.Name)
	probe, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var plan services.ApprovedPlan
	_, err = a.withApproval(ctx, p, message, rev, prefs.Mode, r.Method, func(approved services.ApprovedPlan) (control.Operation, error) {
		if !approved.Adapters.Matches(inventory) || !scope.Matches(a.Engine.NetworkScope()) || a.waitingNetwork.Load() {
			return control.Operation{}, config.ErrPlanChanged
		}
		plan = approved
		a.cancelNATProbe = cancel
		return control.Operation{}, nil
	})
	if err != nil {
		return nil, operationFailure(err)
	}
	defer func() {
		a.approvalMu.Lock()
		a.cancelNATProbe = nil
		a.approvalMu.Unlock()
	}()
	result, err := a.diagnostics.RunApprovedNAT(probe, target.ID, plan)
	if errors.Is(err, services.ErrNATBusy) {
		return nil, control.Failure("busy", "已有 NAT 检测在进行，请查询 nat status")
	}
	if err != nil {
		return nil, operationFailure(err)
	}
	if result.State == "cancelled" {
		return nil, control.Failure("canceled", "NAT 检测已取消，请用 nat status 核对")
	}
	return a.natSummary(result), nil
}
