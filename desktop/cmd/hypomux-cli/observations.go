package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

type linkList []linkData
type trafficData control.TrafficSnapshot
type proxyData control.ProxyStatus
type diagnosticData control.DiagnosticSummary
type preflightData control.PreflightSummary
type reportData struct {
	control.SupportReport
	CLI string `json:"cli_version"`
}

func (rows linkList) validate() error {
	if rows == nil {
		return errors.New("后台未返回链路列表")
	}
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		if r.ID == "" || seen[r.ID] || r.Kind == "" || r.Weight < 1 || r.Weight > 100 || r.Download < 0 || r.Upload < 0 || r.Connections < 0 ||
			(r.SampleValid != nil && *r.SampleValid && r.SampledAt.IsZero()) {
			return errors.New("后台链路信息无效")
		}
		seen[r.ID] = true
	}
	return nil
}

func (t trafficData) validate() error {
	if err := statusData(t.AutomationStatus).validate(); err != nil {
		return err
	}
	if t.Sequence == 0 || t.SampleValid == nil {
		return errors.New("缺少分卡采样序号或总速率有效性标志")
	}
	if err := linkList(t.Adapters).validate(); err != nil {
		return err
	}
	for _, a := range t.Adapters {
		if a.SampleValid == nil || (*a.SampleValid && !a.SampledAt.Equal(t.SampledAt)) {
			return errors.New("分卡速率与总速率采样不一致")
		}
	}
	return nil
}

func (p proxyData) validate() error {
	if p.Phase == "" || (p.Mode != "proxy" && p.Mode != "tun") ||
		(p.Active && (p.Stale || p.Mode != "proxy" || (p.Phase != "running" && p.Phase != "degraded") || p.HTTPPort < 1 || p.HTTPPort > 65535 || p.SOCKSPort < 1 || p.SOCKSPort > 65535)) ||
		(!p.Active && (p.HTTPPort != 0 || p.SOCKSPort != 0 || p.SystemProxyTakeover)) {
		return errors.New("后台当前代理信息无效")
	}
	return nil
}

func (d diagnosticData) validate() error {
	switch d.State {
	case "idle", "running", "completed", "cancelled", "error":
	default:
		return errors.New("后台体检状态无效")
	}
	if d.Results == nil || d.Total < d.Completed || d.Completed != len(d.Results) || (d.State == "completed" && (d.Total == 0 || d.Total != d.Completed || d.CompletedAt.IsZero())) {
		return errors.New("后台体检结果不完整")
	}
	seen := make(map[string]bool, len(d.Results))
	for _, r := range d.Results {
		if r.ID == "" || seen[r.ID] || !slices.Contains([]string{"available", "limited", "unverified"}, r.Status) {
			return errors.New("体检结果链路重复或状态无效")
		}
		seen[r.ID] = true
	}
	return nil
}

// An explicit probe must return exactly the selected set. A read of the
// latest snapshot may instead describe a different run still in progress.
func (d diagnosticData) matches(ids []string) bool {
	if d.State != "completed" || len(ids) != 0 && len(ids) != len(d.Results) {
		return false
	}
	for _, r := range d.Results {
		if len(ids) > 0 && !slices.Contains(ids, r.ID) {
			return false
		}
	}
	return true
}

func (p preflightData) validate() error {
	if !p.Available || p.CheckedAt.IsZero() || p.Issues == nil || p.Selected == nil {
		return errors.New("后台预检结果不完整")
	}
	return nil
}

func (r reportData) validate() error {
	if r.Version.Agent == "" || r.Issues == nil {
		return errors.New("诊断报告不完整")
	}
	if err := statusData(r.Status).validate(); err != nil {
		return err
	}
	if err := linkList(r.Adapters).validate(); err != nil {
		return err
	}
	if err := diagnosticData(r.Diagnostics).validate(); err != nil {
		return err
	}
	if r.Preflight.Available {
		return preflightData(r.Preflight).validate()
	}
	return nil
}

func rates(down, up float64, valid *bool) string {
	if valid != nil && !*valid {
		return "↓ —   ↑ —  暂无有效采样"
	}
	return fmt.Sprintf("↓ %.2f MB/s   ↑ %.2f MB/s", down/1e6, up/1e6)
}

func statusLine(s statusData, res output) string {
	var notices []string
	if s.Stale {
		notices = append(notices, "数据已过期")
	}
	if s.CleanupPending {
		notices = append(notices, "网络需要清理")
	}
	if s.SystemProxyTakeover != nil {
		if *s.SystemProxyTakeover {
			notices = append(notices, "已接管系统代理")
		} else {
			notices = append(notices, "手动代理，端口见 proxy show")
		}
	}
	switch s.Connectivity {
	case "verified":
		notices = append(notices, "联网探测已通过")
	case "unverified":
		notices = append(notices, "联网探测未通过，请核对实际访问")
	case "skipped":
		notices = append(notices, "已跳过联网探测")
	case "unknown":
		if s.Phase == "running" || s.Phase == "degraded" {
			notices = append(notices, "联网状态未知")
		}
	}
	if s.IPv4OnlyFallback {
		notices = append(notices, "仅 IPv4")
	}
	if res.Reconnected {
		notices = append(notices, "已重新连接后台")
	}
	if res.Skipped != 0 {
		notices = append(notices, fmt.Sprintf("跳过 %d 个状态序号", res.Skipped))
	}
	line := fmt.Sprintf("%s · %s · %s   %s   %d 个连接", s.Phase, s.Mode, s.Strategy, rates(s.Download, s.Upload, s.SampleValid), s.Connections)
	if len(notices) > 0 {
		line += " · " + strings.Join(notices, " · ")
	}
	return line + "\n"
}

func (rows linkList) text() string {
	if len(rows) == 0 {
		return "暂无链路\n"
	}
	var b strings.Builder
	for _, r := range rows {
		label := "未选择"
		if r.Allowed {
			label = "允许出口"
		}
		if r.Selected {
			label = "已选择"
		}
		if r.Participating != nil && *r.Participating {
			label = "聚合中"
		}
		if r.Online != nil && !*r.Online {
			label += " · 离线"
		} else if r.IPv4Available != nil && !*r.IPv4Available {
			label += " · 无 IPv4"
		}
		fmt.Fprintf(&b, "  %s  %s · %s · 权重 %d  %s  %d 个连接  %s\n", r.ID, r.Kind, label, r.Weight, rates(r.Download, r.Upload, r.SampleValid), r.Connections, r.Health)
	}
	return b.String()
}

func (p proxyData) text() string {
	if p.Stale {
		return "状态已过期，暂时无法确认代理端口\n"
	}
	if !p.Active {
		return fmt.Sprintf("当前没有生效的本机代理 · %s · %s\n", p.Phase, p.Mode)
	}
	takeover := "未接管系统代理"
	if p.SystemProxyTakeover {
		takeover = "已接管系统代理"
	}
	return fmt.Sprintf("HTTP    http://127.0.0.1:%d\nSOCKS5  socks5://127.0.0.1:%d\n%s\n", p.HTTPPort, p.SOCKSPort, takeover)
}

func findings(rows []control.Finding) string {
	var b strings.Builder
	for _, item := range rows {
		fmt.Fprintf(&b, "  [%s] %s", item.Level, item.Code)
		if item.LinkID != "" {
			fmt.Fprintf(&b, "  %s", item.LinkID)
		}
		fmt.Fprintf(&b, "  %s\n", item.Hint)
	}
	return b.String()
}

func (d diagnosticData) text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "网络体检 · %s · %d/%d", d.State, d.Completed, d.Total)
	if !d.CompletedAt.IsZero() {
		b.WriteString(" · " + d.CompletedAt.Local().Format("2006-01-02 15:04:05"))
	}
	b.WriteString("\n")
	for _, r := range d.Results {
		fmt.Fprintf(&b, "%s · %s", r.ID, r.Status)
		if r.LossRate != nil {
			fmt.Fprintf(&b, " · ICMP 未响应 %d%%", *r.LossRate)
		}
		if r.AvgLatencyMS != nil {
			fmt.Fprintf(&b, " · 时延 %d ms", *r.AvgLatencyMS)
		}
		if r.JitterMS != nil {
			fmt.Fprintf(&b, " · 抖动 %d ms", *r.JitterMS)
		}
		b.WriteString("\n" + findings(r.Issues))
	}
	if d.Hint != "" {
		b.WriteString(d.Hint + "\n")
	}
	return b.String()
}

func (p preflightData) text() string {
	if !p.Available {
		return "暂无 TUN 预检记录，可运行 hypomux-cli preflight\n"
	}
	ready := "未就绪"
	if p.Ready {
		ready = "已就绪"
	}
	return fmt.Sprintf("TUN 预检 · %s · %d 张已选网卡 · %s\n%s", ready, len(p.Selected), p.CheckedAt.Local().Format("2006-01-02 15:04:05"), findings(p.Issues))
}

func (r reportData) text() string {
	return fmt.Sprintf("HypoMux 诊断报告 · CLI %s · Agent %s\n", r.CLI, r.Version.Agent) + statusLine(statusData(r.Status), output{}) +
		findings(r.Issues) + linkList(r.Adapters).text() + "\n" + diagnosticData(r.Diagnostics).text() + "\n" + preflightData(r.Preflight).text()
}
