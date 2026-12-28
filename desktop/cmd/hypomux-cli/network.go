package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func (o *options) addWeight(id, raw string) error {
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 100 || id == "" || len(id) > 96 || o.edit.Weights[id] != 0 || len(o.edit.Weights) >= 64 {
		return errors.New("请为不同网卡指定 1–100 的整数权重，例如 --weight link-xxx=3")
	}
	if o.edit.Weights == nil {
		o.edit.Weights = make(map[string]int)
	}
	o.edit.Weights[id] = n
	return nil
}

func (o *options) parseEdit(path string, tail []string) error {
	if path != "configure" && (o.edit.Mode != "" || o.strategy != "" || len(o.edit.Adapters) > 0 || len(o.edit.Weights) > 0) {
		return errors.New("组合修改请使用 configure")
	}
	switch path {
	case "mode set":
		if len(tail) != 1 {
			return errors.New("请指定一种模式 proxy 或 tun")
		}
		o.edit.Mode = tail[0]
	case "adapters select":
		if len(tail) == 0 {
			return errors.New("请至少选择一张网卡")
		}
		o.edit.Adapters = tail
	case "adapters weight":
		if len(tail) != 2 {
			return errors.New("请指定网卡 ID 和权重")
		}
		return o.addWeight(tail[0], tail[1])
	case "configure":
		if len(tail) != 0 {
			return errors.New("请使用 configure --help 查看参数")
		}
		o.edit.Strategy = o.strategy
	}
	if o.edit.Mode != "" && o.edit.Mode != "proxy" && o.edit.Mode != "tun" {
		return errors.New("模式只支持 proxy 或 tun")
	}
	if o.edit.Strategy != "" && !control.ValidSchedulingStrategy(o.edit.Strategy) {
		return errors.New("请提供有效的 --strategy")
	}
	if o.edit.Mode == "" && o.edit.Strategy == "" && len(o.edit.Adapters) == 0 && len(o.edit.Weights) == 0 {
		return errors.New("请至少指定一项网络变更")
	}
	for i, id := range o.edit.Adapters {
		if id == "" || len(id) > 96 || i >= 64 || slices.Contains(o.edit.Adapters[:i], id) {
			return errors.New("请指定 1 至 64 个不同的匿名网卡 ID")
		}
	}
	for id := range o.edit.Weights {
		if len(o.edit.Adapters) > 0 && !slices.Contains(o.edit.Adapters, id) {
			return errors.New("请只为变更后选中的网卡设置权重")
		}
	}
	return nil
}

type networkData control.NetworkSettings
type changeData control.NetworkChange
type gatewayData control.GatewaySummary
type steamData control.SteamSummary
type rulesData control.RulesSummary
type latestData control.LatestOperation

func validPlan(p control.NetworkPlan) bool {
	if (p.Mode != "proxy" && p.Mode != "tun") || !control.ValidSchedulingStrategy(p.Strategy) || p.Adapters == nil {
		return false
	}
	seen := map[string]bool{}
	for _, row := range p.Adapters {
		if row.ID == "" || seen[row.ID] || row.Weight < 1 || row.Weight > 100 {
			return false
		}
		seen[row.ID] = true
	}
	return true
}

func (s networkData) validate() error {
	switch s.State {
	case "saved", "unknown":
		if validPlan(s.Saved) && s.Active == nil {
			return nil
		}
	case "applied", "partial", "restart_required":
		if validPlan(s.Saved) && s.Active != nil && validPlan(*s.Active) {
			return nil
		}
	}
	return errors.New("后台网络配置响应不完整")
}

func decodeChange(raw json.RawMessage, request control.NetworkEdit, preview bool) (changeData, error) {
	c, err := decode[changeData](raw, "requires_approval", "restart_required", "connections")
	if err != nil {
		return c, err
	}
	mismatch := errors.New("后台网络变更回执与请求不符")
	if !validPlan(c.Before) || !validPlan(c.After) || c.Connections < 0 || !c.RequiresApproval ||
		(preview && c.State != "preview") || (!preview && (c.RestartRequired || (c.State != "applied" && c.State != "saved"))) ||
		(c.RestartRequired != (c.ExistingConnections == "requires_stop")) ||
		!slices.Contains([]string{"none", "retained", "requires_stop"}, c.ExistingConnections) {
		return c, mismatch
	}
	// An operation lookup has no original edit to compare with the receipt.
	if request.Mode == "" && request.Strategy == "" && len(request.Adapters) == 0 && len(request.Weights) == 0 {
		return c, nil
	}
	if request.Mode == "" {
		request.Mode = c.Before.Mode
	}
	if request.Strategy == "" {
		request.Strategy = c.Before.Strategy
	}
	if request.Mode != c.After.Mode || request.Strategy != c.After.Strategy {
		return c, mismatch
	}
	previous := make(map[string]int, len(c.Before.Adapters))
	preserve := len(request.Adapters) == 0
	for _, row := range c.Before.Adapters {
		previous[row.ID] = row.Weight
		if preserve {
			request.Adapters = append(request.Adapters, row.ID)
		}
	}
	if len(request.Adapters) != len(c.After.Adapters) {
		return c, mismatch
	}
	weights := make(map[string]int)
	for i, row := range c.After.Adapters {
		if request.Adapters[i] != row.ID {
			return c, mismatch
		}
		if prior, known := previous[row.ID]; known && request.Weights[row.ID] == 0 && row.Weight != prior {
			return c, mismatch
		}
		weights[row.ID] = row.Weight
	}
	for id, w := range request.Weights {
		if weights[id] != w {
			return c, mismatch
		}
	}
	return c, nil
}

func (g gatewayData) validate() error {
	if g.Unit != "bit/s" || g.Paths == nil || !slices.Contains([]string{"inactive", "no_samples", "observed", "stale"}, g.State) {
		return errors.New("网关状态或速率单位无效")
	}
	for _, p := range g.Paths {
		if p.ID == "" || p.Exit == "" || p.Server == "" || p.SampledAt.IsZero() || p.TCP < 0 || p.UDP < 0 || p.RTT < 0 ||
			!slices.Contains([]string{"active", "degraded", "offline", "connecting", "idle", "stale"}, p.State) {
			return errors.New("网关线路采样无效")
		}
	}
	return nil
}

func (s steamData) validate() error {
	if !slices.Contains([]string{"offline", "unsupported", "stopped", "disabled", "running", "unknown"}, s.State) {
		return errors.New("Steam 优选状态无效")
	}
	return nil
}

func (s rulesData) validate() error {
	if !slices.Contains([]string{"saved", "unknown", "compatible", "restart_required"}, s.State) ||
		s.Enabled < 0 || s.Enabled > s.Total || s.Process < 0 || s.IP < 0 || s.Domain < 0 || s.Enabled != s.Process+s.IP+s.Domain ||
		s.EnabledSubscriptions < 0 || s.EnabledSubscriptions > s.Subscriptions || s.PendingDownloads < 0 || s.PendingDownloads > s.Subscriptions {
		return errors.New("规则统计无效")
	}
	return nil
}

func planText(plan control.NetworkPlan) string {
	var names []string
	for _, m := range plan.Adapters {
		names = append(names, fmt.Sprintf("%s × %d", m.ID, m.Weight))
	}
	if len(names) == 0 {
		names = []string{"未选择网卡"}
	}
	return fmt.Sprintf("%s · %s · %s", plan.Mode, plan.Strategy, strings.Join(names, "、"))
}

func (s networkData) text() string {
	text := "网络配置 · " + s.State + "\n已保存  " + planText(s.Saved) + "\n"
	if s.Active != nil {
		text += "生效中  " + planText(*s.Active) + "\n"
	}
	return text
}

func (c changeData) text() string {
	return fmt.Sprintf("网络变更 · %s\n变更前  %s\n变更后  %s\n%s\n", c.State, planText(c.Before), planText(c.After), c.Hint)
}

func (s latestData) text() string { return "本次后台暂无 CLI 操作记录\n" }

func (g gatewayData) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "网关 · %s · %d 条线路\n", g.State, len(g.Paths))
	for _, p := range g.Paths {
		server := p.Server
		if p.Alternate {
			server += "（备选）"
		}
		fmt.Fprintf(&b, "%s · %s · %s · %s", p.Exit, server, p.ID, p.State)
		if p.State != "stale" && p.State != "offline" {
			fmt.Fprintf(&b, "  ↓ %.3f Mbit/s  ↑ %.3f Mbit/s  TCP %d  UDP %d", float64(p.Down)/1e6, float64(p.Up)/1e6, p.TCP, p.UDP)
			if p.RTT > 0 {
				fmt.Fprintf(&b, "  RTT %.1f ms", p.RTT)
			}
		}
		b.WriteByte('\n')
	}
	if g.AlternateInUse {
		b.WriteString("当前有流量或连接使用备选节点\n")
	}
	return b.String()
}

func (s steamData) text() string {
	toggle := func(enabled bool) string {
		if enabled {
			return "开启"
		}
		return "关闭"
	}
	live := "暂无数据"
	if s.Available {
		live = toggle(s.Enabled)
	}
	return fmt.Sprintf("Steam 下载优选 · 已保存%s · 运行时%s · %s\n识别 %d · 有效替换 %d · 回退 %d · 传输失败 %d\n优选流量 %d B · 原线路 %d B\n", toggle(s.Configured), live, s.State, s.Recognized, s.Replacements, s.Fallbacks, s.Failures, s.SwitchedBytes, s.OriginalBytes)
}

func (s rulesData) text() string {
	return fmt.Sprintf("分流规则 · %s %s\n启用 %d/%d · 进程 %d · 域名 %d · IP %d\n订阅启用 %d/%d · 待下载 %d\n", s.State, s.RestartReason, s.Enabled, s.Total, s.Process, s.Domain, s.IP, s.EnabledSubscriptions, s.Subscriptions, s.PendingDownloads)
}
