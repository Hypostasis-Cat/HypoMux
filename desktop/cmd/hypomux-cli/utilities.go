package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

type permission struct {
	Command string `json:"command"`
	Method  string `json:"method"`
	State   string `json:"state"`
}

type permissionData []permission

func permissionsFor(hello control.Hello) permissionData {
	var rows permissionData
	for _, spec := range commands {
		if !(options{command: spec}).needsApproval() {
			continue
		}
		row := permission{Command: spec.path, Method: spec.method}
		switch {
		case slices.Contains(hello.DisabledMethods, spec.method):
			row.State = "disabled"
		case slices.Contains(hello.Methods, spec.method):
			row.State = "approval_required"
		default:
			row.State = "unavailable"
		}
		rows = append(rows, row)
	}
	return rows
}

func (rows permissionData) text() string {
	var b strings.Builder
	labels := map[string]string{"approval_required": "需本机确认", "disabled": "桌面已禁用", "unavailable": "当前后台未提供"}
	for _, row := range rows {
		fmt.Fprintf(&b, "%-16s  %s\n", row.Command, labels[row.State])
	}
	b.WriteString("权限管理入口为桌面端「设置 → 高级网络 → 本地自动化」。\n")
	return b.String()
}

type hotspotData control.HotspotSummary
type sharingPreview control.HotspotPreview
type natData control.NATSummary
type firewallData control.NATFirewallSummary
type wfpData control.WFPSummary

func decodeHotspot(raw json.RawMessage, method string) (hotspotData, error) {
	h, err := decode[hotspotData](raw, "ready", "clients", "sharing_verified", "cleanup_complete")
	if err != nil {
		return h, err
	}
	if !slices.Contains([]string{"running", "starting", "stopped", "stopping", "failed", "unknown"}, h.State) ||
		h.Clients < 0 || h.State != "running" && (h.SharingVerified || h.Clients != 0 || h.GatewayReady || h.SharingCheck != "") ||
		h.SharingCheck != "" && ((h.SharingCheck == "verified") != h.SharingVerified ||
			!slices.Contains([]string{"verified", "unobserved", "transitional", "query_error"}, h.SharingCheck)) ||
		!slices.Contains([]string{"", "auto", "2.4", "5"}, h.Band) ||
		method == "sharing.start" && h.State != "running" || method == "sharing.stop" && (h.State != "stopped" || !h.CleanupComplete) {
		return h, errors.New("热点状态无效或与操作不符")
	}
	return h, nil
}

func decodeSharingPreview(raw json.RawMessage, method string) (sharingPreview, error) {
	var review struct {
		Action           string          `json:"action"`
		Current          json.RawMessage `json:"current"`
		RequiresApproval bool            `json:"requires_approval"`
	}
	if json.Unmarshal(raw, &review) != nil || review.Action != method || !review.RequiresApproval {
		return sharingPreview{}, errors.New("热点预览缺少确认要求或与操作不符")
	}
	h, err := decodeHotspot(review.Current, "")
	if err != nil || method == "sharing.stop" && h.State != "running" ||
		method == "sharing.start" && (!h.Ready || !h.CleanupComplete || (h.State != "stopped" && h.State != "failed")) {
		return sharingPreview{}, errors.New("热点预览与当前状态不符")
	}
	return sharingPreview{Action: method, Current: control.HotspotSummary(h), RequiresApproval: true}, nil
}

func (h hotspotData) text() string {
	text := "热点 · " + h.State
	switch h.State {
	case "running":
		text += fmt.Sprintf(" · %d 台设备", h.Clients)
		if h.GatewayReady {
			text += " · 本地网关就绪"
		}
		if h.SharingVerified {
			text += " · 已验证共享出口"
		} else {
			text += " · 尚未验证共享出口"
			switch h.SharingCheck {
			case "unobserved":
				text += "（Windows ICS 未返回共享接口）"
			case "transitional":
				text += "（共享接口正在切换）"
			case "query_error":
				text += "（共享状态读取失败，后台将重试）"
			}
		}
	case "stopped":
		if !h.CleanupComplete {
			text += " · 请在桌面检查热点清理状态"
		} else if h.Ready {
			text += " · TUN 已就绪"
		} else {
			text += " · 开启热点前请启动 TUN 聚合"
		}
	case "failed":
		if !h.CleanupComplete {
			text += " · 请在桌面检查热点清理状态"
		}
	}
	return text + "\n"
}

func (p sharingPreview) text() string {
	action := "将用桌面保存的配置开启热点并共享当前 TUN 出口"
	if p.Action == "sharing.stop" {
		action = fmt.Sprintf("将停止热点并断开 %d 台设备，保留当前聚合", p.Current.Clients)
	}
	return "仅预览 · " + action + "。提交时需本机确认。\n"
}

func (n natData) validate() error {
	if n.Attempts == nil || n.DurationMS < 0 || !slices.Contains([]string{"idle", "running", "completed", "cancelled", "inconclusive", "unknown"}, n.State) ||
		n.State != "idle" && n.State != "unknown" && (n.Adapter == "" || n.StartedAt.IsZero()) ||
		(n.State == "completed" || n.State == "inconclusive") && n.CompletedAt.Before(n.StartedAt) ||
		n.State == "completed" && (n.NATType == "" || n.NATType == "inconclusive" || n.FirewallLimited) ||
		n.State == "inconclusive" && n.NATType != "" && n.NATType != "unknown" && n.NATType != "inconclusive" {
		return errors.New("NAT 检测结果不完整")
	}
	if !slices.Contains([]string{"", "direct", "full_cone", "restricted_cone", "port_restricted_cone", "symmetric", "unknown", "inconclusive"}, n.NATType) {
		return errors.New("NAT 类型无效")
	}
	if control.NATBehaviorCode(n.Mapping) != n.Mapping || control.NATBehaviorCode(n.Filtering) != n.Filtering ||
		slices.ContainsFunc(n.Attempts, func(s string) bool { return control.NATAttemptCode(s) != s }) {
		return errors.New("NAT 行为或探测结果代码无效")
	}
	return nil
}

func (n natData) text() string {
	if n.State == "idle" {
		return "本次后台尚未执行 NAT 检测\n"
	}
	label := map[string]string{"direct": "直连", "full_cone": "完全锥形", "restricted_cone": "受限锥形", "port_restricted_cone": "端口受限锥形", "symmetric": "对称型"}
	line := fmt.Sprintf("IPv4 NAT · %s · %s", n.State, n.Adapter)
	if n.State == "completed" || n.State == "inconclusive" {
		kind := label[n.NATType]
		if kind == "" {
			kind = "未确定"
		}
		line += fmt.Sprintf(" · %s · %d 次尝试 · %d ms", kind, len(n.Attempts), n.DurationMS)
		behavior := map[string]string{
			"direct": "直连", "endpoint_independent": "与端点无关", "address_dependent": "地址相关",
			"address_port_dependent": "地址和端口相关", "inconclusive": "未确定", "unknown": "未知", "": "未确定",
		}
		line += fmt.Sprintf("\n映射行为 %s · 过滤行为 %s", behavior[n.Mapping], behavior[n.Filtering])
		if n.MappingObserved != nil {
			if *n.MappingObserved {
				line += " · 已收到 STUN 映射地址"
			} else {
				line += " · 未收到 STUN 映射地址"
			}
		}
		if n.FirewallLimited {
			line += "\nWindows 防火墙可能阻止其他端点的回包，无法确认过滤行为。可用 nat firewall 核对"
		} else if n.State == "inconclusive" && len(n.Attempts) > 0 {
			reasons := map[string]string{
				"unsupported": "服务器不支持完整行为探测", "fake_ip": "解析到虚拟地址", "timeout": "等待回包超时",
				"resolve_failed": "服务器解析失败", "invalid_response": "回包无效", "network_error": "网络错误", "unknown": "未知原因",
			}
			var details []string
			for _, code := range n.Attempts {
				if reason := reasons[code]; reason != "" && !slices.Contains(details, reason) {
					details = append(details, reason)
				}
			}
			if len(details) > 0 {
				line += "\n" + strings.Join(details, "、")
			}
		}
	}
	return line + "\n"
}

func (f firewallData) text() string {
	switch {
	case !f.Supported:
		return "当前系统不支持检测 Windows 防火墙\n"
	case !f.Enabled:
		return "Windows 防火墙未启用\n"
	case f.Allowed:
		return "检测到此后台的 UDP 入站放行规则\n"
	default:
		return "未检测到此后台的 UDP 入站放行规则，可能影响 NAT 检测。请在桌面 NAT 页面核对。\n"
	}
}

func (w wfpData) validate() error {
	if w.CheckedAt.IsZero() || !w.Supported && w.EngineAvailable {
		return errors.New("WFP 检查结果不完整")
	}
	return nil
}

func (w wfpData) text() string {
	if !w.Supported {
		return "当前系统不支持 WFP\n"
	}
	state, strict := "可访问", "关闭"
	if !w.EngineAvailable {
		state = "当前后台无法访问"
	}
	if w.StrictRoute {
		strict = "开启"
	}
	line := fmt.Sprintf("WFP 引擎 · %s · 严格路由设置%s", state, strict)
	if w.RememberedFailure {
		line += " · 已记录兼容性问题"
	}
	if !w.EngineAvailable || w.RememberedFailure {
		line += "\n请在桌面「设置 → 高级网络」中检查 WFP 兼容性"
	}
	return line + "\n"
}
