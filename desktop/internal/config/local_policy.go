package config

import (
	"fmt"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"net"
	"slices"
	"strings"
)

// These overrides are independent of the manual and subscribed routing files.
// Removing them restores the original unmatched action and application rules.
type LocalPolicy struct {
	GameMode       bool        `json:"game_mode,omitempty"`
	DisableStartup bool        `json:"disable_startup,omitempty"`
	ReuseRecent    bool        `json:"reuse_recent,omitempty"`
	OnlyApps       bool        `json:"only_apps,omitempty"`
	Apps           []LocalApp  `json:"apps,omitempty"`
	Sticky         []string    `json:"sticky,omitempty"`
	Links          []LocalLink `json:"links,omitempty"`
}
type LocalApp struct {
	Process  string `json:"process"`
	Domain   string `json:"domain,omitempty"`
	Port     int    `json:"port,omitempty"`
	Download int    `json:"download_kib,omitempty"`
	Upload   int    `json:"upload_kib,omitempty"`
}
type LocalLink struct {
	ReferenceMbps int    `json:"reference_mbps,omitempty"`
	ID            string `json:"id"`
	Role          string `json:"role"`
	Daily         int    `json:"daily_mib,omitempty"`
	Monthly       int    `json:"monthly_mib,omitempty"`
}

func (p LocalPolicy) Clone() LocalPolicy {
	p.Apps = slices.Clone(p.Apps)
	p.Sticky = slices.Clone(p.Sticky)
	p.Links = slices.Clone(p.Links)
	return p
}
func (p LocalPolicy) Equal(q LocalPolicy) bool {
	return p.GameMode == q.GameMode && p.DisableStartup == q.DisableStartup && p.ReuseRecent == q.ReuseRecent &&
		p.OnlyApps == q.OnlyApps && slices.Equal(p.Apps, q.Apps) && slices.Equal(p.Sticky, q.Sticky) && slices.Equal(p.Links, q.Links)
}
func (p LocalPolicy) Empty() bool {
	return !p.GameMode && !p.DisableStartup && !p.ReuseRecent && !p.OnlyApps && len(p.Apps)+len(p.Links)+len(p.Sticky) == 0
}

func policyDomain(d string) bool {
	if d == "" || net.ParseIP(d) != nil || len(d) > 253 || strings.ContainsAny(d, "*:/\\ ") {
		return false
	}
	for _, label := range strings.Split(d, ".") {
		if len(label) < 1 || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, c := range strings.ToLower(label) {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
func (p LocalPolicy) Validate(defaultOutbound string) error {
	defaultOutbound = strings.TrimSpace(defaultOutbound)
	if p.OnlyApps && routing.Remote(defaultOutbound) {
		return fmt.Errorf("使用全局云端出口前，请先关闭仅应用聚合")
	}
	if p.OnlyApps && routing.ProxyID(defaultOutbound) != "" {
		return fmt.Errorf("使用全局默认代理前，请先关闭仅应用聚合")
	}
	if p.OnlyApps && (len(p.Apps) == 0 || defaultOutbound == routing.OutboundReject || strings.HasPrefix(defaultOutbound, "nic_")) {
		return fmt.Errorf("仅应用聚合需要指定应用，且不能替换拒绝或指定网卡的默认规则")
	}
	if len(p.Links) > 64 || len(p.Sticky) > 128 || len(p.Apps) > 32 {
		return fmt.Errorf("本地策略数量超过允许范围")
	}
	names := map[string]bool{}
	for _, v := range p.Apps {
		name := strings.ToLower(v.Process)
		if name != strings.TrimSpace(name) || len(name) > 240 || len(name) <= 4 || strings.ContainsAny(name, "<>:\"/\\|?*\x00\n\r") || !strings.HasSuffix(name, ".exe") || names[name] {
			return fmt.Errorf("请填写不重复的应用文件名，如 steam.exe")
		}
		if name == "hypomux.exe" || name == "hypomux-engine.exe" || name == "sing-box.exe" {
			return fmt.Errorf("不能对聚合组件自身设置分流")
		}
		names[name] = true
		if v.Domain != "" && !policyDomain(v.Domain) || v.Port < 0 || v.Port > 65535 || v.Download < 0 || v.Upload < 0 || v.Download > 1048576 || v.Upload > 1048576 {
			return fmt.Errorf("请检查域名、端口和限速值")
		}
	}
	for _, host := range p.Sticky {
		if !policyDomain(host) {
			return fmt.Errorf("保持出口需要准确的主机名")
		}
	}
	ids := map[string]bool{}
	for _, v := range p.Links {
		if v.ReferenceMbps < 0 || v.ReferenceMbps > 1000000 {
			return fmt.Errorf("参考下行需为 0 至 1000000 Mbps")
		}
		if v.ID == "" || len(v.ID) > 512 || ids[v.ID] || (v.Role != "always" && v.Role != "busy" && v.Role != "backup") || v.Daily < 0 || v.Monthly < 0 || v.Daily > 1<<30 || v.Monthly > 1<<30 {
			return fmt.Errorf("请检查网卡角色和用量上限")
		}
		ids[v.ID] = true
	}
	return nil
}
