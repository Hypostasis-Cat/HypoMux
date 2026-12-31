package services

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

type tunDNSEgressDecision struct {
	Adapter       AdapterView
	Mode          string
	Source        string
	Ambiguous     bool
	Detail        string
	preferredKind string // Set only for routes targeting a whole group.
}

// The alias comes from the route's Windows interface LUID. An IPv6 interface
// index can differ from net.Interface.Index (the IPv4 index) on the same NIC.
func defaultDNSRouteAdapter(routes []networkRoute) (string, bool) {
	var best networkRoute
	found := false
	for _, route := range routes {
		if !route.Connected || !route.MetadataKnown || !route.Prefix.IsValid() || route.Prefix.Bits() != 0 || route.InterfaceIndex == 0 || route.Alias == "" || route.ownTUN() {
			continue
		}
		if !found || route.Metric < best.Metric || (route.Metric == best.Metric && route.InterfaceIndex < best.InterfaceIndex) {
			best, found = route, true
		}
	}
	return best.Alias, found
}

func resolveTUNDNSEgress(
	settings config.Profile,
	selected []AdapterView,
	rules []routing.Rule,
	systemDefaultID string,
	systemDefaultErr error,
) (tunDNSEgressDecision, error) {
	if len(selected) == 0 {
		return tunDNSEgressDecision{}, errors.New("无法选择 DNS 出口：没有已启用的网卡")
	}

	switch settings.DNSEgressMode {
	case config.DNSEgressAdapter:
		adapter, ok := selectedAdapterByID(selected, settings.DNSAdapterID)
		if !ok {
			return tunDNSEgressDecision{}, fmt.Errorf(
				"指定的 DNS 出口网卡 %q 未启用或当前不可用，请在设置中重新选择",
				settings.DNSAdapterID,
			)
		}
		return tunDNSEgressDecision{
			Adapter: adapter, Mode: config.DNSEgressAdapter, Source: "explicit_adapter",
		}, nil
	case config.DNSEgressSystem:
		if systemDefaultErr != nil {
			return tunDNSEgressDecision{}, fmt.Errorf("读取 Windows 默认路由失败：%w", systemDefaultErr)
		}
		adapter, ok := adapterForSystemRoute(selected, systemDefaultID)
		if !ok {
			return tunDNSEgressDecision{}, fmt.Errorf(
				"Windows 默认路由网卡 %q 未在 HypoMux 中启用，请启用该网卡或改用自动 DNS 出口",
				systemDefaultID,
			)
		}
		return tunDNSEgressDecision{
			Adapter: adapter, Mode: config.DNSEgressSystem, Source: "system_default_route",
		}, nil
	case "", config.DNSEgressAuto:
		return resolveAutomaticTUNDNSEgress(selected, rules, settings.DefaultOutbound, systemDefaultID, systemDefaultErr), nil
	default:
		return tunDNSEgressDecision{}, fmt.Errorf("不支持的 DNS 出口模式：%s", settings.DNSEgressMode)
	}
}

func resolveAutomaticTUNDNSEgress(
	selected []AdapterView,
	rules []routing.Rule,
	defaultOutbound string,
	systemDefaultID string,
	systemDefaultErr error,
) tunDNSEgressDecision {
	var ipv4, ipv6 string
	for _, rule := range rules {
		if rule.Disabled || rule.MatchType != routing.MatchIP {
			continue
		}
		switch rule.Value {
		case "0.0.0.0/0":
			ipv4 = routing.BaseOutbound(rule.Outbound)
		case "::/0":
			ipv6 = routing.BaseOutbound(rule.Outbound)
		}
	}

	v4, ok4 := dnsForDefaultChannel(selected, ipv4, systemDefaultID, "ipv4_default_rule")
	v6, ok6 := dnsForDefaultChannel(selected, ipv6, systemDefaultID, "ipv6_default_rule")
	if ok4 {
		if ok6 && !strings.EqualFold(v4.Adapter.ID, v6.Adapter.ID) {
			v4.Ambiguous = true
			v4.Detail = fmt.Sprintf("IPv4 与 IPv6 默认分流出口不同；DNS 查询优先跟随 IPv4 出口 %s", v4.Adapter.Name)
		}
		return v4
	}
	if ok6 {
		return v6
	}
	// Only an explicit catch-all may opt a dedicated link into automatic DNS.
	// An aggregation/direct/reject catch-all also takes precedence over final.
	if members := poolMembers(selected); len(members) > 0 {
		selected = members
		if ipv4 == "" && ipv6 == "" {
			if d, ok := dnsForDefaultChannel(members, routing.BaseOutbound(defaultOutbound), systemDefaultID, "global_default_rule"); ok {
				return d
			}
		}
	}
	if adapter, ok := adapterForSystemRoute(selected, systemDefaultID); ok {
		return tunDNSEgressDecision{
			Adapter: adapter, Mode: config.DNSEgressAuto, Source: "system_default_route",
		}
	}

	adapter := lowestMetricAdapter(selected)
	detail := "Windows 默认路由不在已启用网卡中；已按最低接口跃点值选择 DNS 出口"
	if systemDefaultErr != nil {
		detail = fmt.Sprintf("无法读取 Windows 默认路由（%v）；已按最低接口跃点值选择 DNS 出口", systemDefaultErr)
	}
	return tunDNSEgressDecision{
		Adapter: adapter, Mode: config.DNSEgressAuto, Source: "metric_fallback",
		Ambiguous: len(selected) > 1, Detail: detail,
	}
}

// nic_wifi and nic_ethernet are channel names, not stable device IDs.
// Match the route compiler's group before choosing a physical DNS binding.
func dnsForDefaultChannel(links []AdapterView, outbound, systemDefaultID, source string) (tunDNSEgressDecision, bool) {
	d := tunDNSEgressDecision{Mode: config.DNSEgressAuto, Source: source}
	id, ok := strings.CutPrefix(outbound, "nic_")
	if !ok {
		return d, false
	}
	if outbound != networkplan.Wired && outbound != networkplan.Wireless {
		d.Adapter, ok = selectedAdapterByID(links, id)
		return d, ok
	}
	var group []AdapterView
	for _, target := range networkplan.Targets(routing.Links(links))[outbound] {
		if a, found := selectedAdapterByID(links, target); found {
			group = append(group, a)
		}
	}
	if len(group) == 0 {
		return d, false
	}
	if d.Adapter, ok = adapterForSystemRoute(group, systemDefaultID); !ok {
		d.Adapter = lowestMetricAdapter(group)
	}
	d.preferredKind = d.Adapter.Kind
	return d, true
}

// Only a fresh OS route can identify its interface by the current alias.
// A stored device ID must never fall back to a display name.
func adapterForSystemRoute(adapters []AdapterView, alias string) (AdapterView, bool) {
	if alias == "" {
		return AdapterView{}, false
	}
	for _, a := range adapters {
		if a.Operational && strings.EqualFold(a.Name, alias) {
			return a, true
		}
	}
	return selectedAdapterByID(adapters, alias)
}

func selectedAdapterByID(selected []AdapterView, id string) (AdapterView, bool) {
	id = strings.TrimSpace(id)
	for _, adapter := range selected {
		if adapter.Operational && adapter.ID == id {
			return adapter, true
		}
	}
	for _, adapter := range selected {
		if adapter.Operational && strings.EqualFold(adapter.ID, id) {
			return adapter, true
		}
	}
	return AdapterView{}, false
}

func lowestMetricAdapter(selected []AdapterView) AdapterView {
	candidates := append([]AdapterView(nil), selected...)
	sortByAdapterMetric(candidates)
	return candidates[0]
}

func sortByAdapterMetric(candidates []AdapterView) {
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i].Metric, candidates[j].Metric
		if left < 0 {
			left = int(^uint(0) >> 1)
		}
		if right < 0 {
			right = int(^uint(0) >> 1)
		}
		if left != right {
			return left < right
		}
		return strings.ToLower(candidates[i].Name) < strings.ToLower(candidates[j].Name)
	})
}
