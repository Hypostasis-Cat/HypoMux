package services

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
)

// One immutable inventory feeds preflight, route validation and Core startup.
// Only the OS supplies interface names, addresses and family-specific indexes.
type networkPlan struct {
	networkplan.Plan
	bindings    []AdapterView
	rules       []RoutingRule
	dns, bypass tunDNSEgressDecision
}

func poolMembers(adapters []AdapterView) []AdapterView {
	var pool []AdapterView
	for _, a := range adapters {
		if a.Operational && a.Selected {
			pool = append(pool, a)
		}
	}
	return pool
}

func planLinks(adapters []AdapterView) []networkplan.Link {
	links := make([]networkplan.Link, 0, len(adapters))
	for _, a := range adapters {
		links = append(links, networkplan.Link{ID: a.ID, Name: a.Name, Kind: a.Kind, Ready: a.Operational, Member: a.Selected, Allowed: a.Allowed})
	}
	return links
}

func availableRoutingOutbounds(adapters []AdapterView) map[string]struct{} {
	available := map[string]struct{}{networkplan.Aggregation: {}, networkplan.Direct: {}, OutboundReject: {}}
	for target := range networkplan.Targets(planLinks(adapters)) {
		available[target] = struct{}{}
	}
	return available
}

func exitReferences(settings AppSettings) []networkplan.Reference {
	var refs []networkplan.Reference
	add := func(target, label string) {
		if strings.HasPrefix(target, "nic_") {
			refs = append(refs, networkplan.Reference{Target: target, Label: label})
		}
	}
	add(settings.DefaultOutbound, "全局默认规则")
	for i, r := range settings.RoutingRules {
		if !r.Disabled {
			add(r.Outbound, fmt.Sprintf("第 %d 条分流规则", i+1))
		}
	}
	for i, set := range settings.RuleSets {
		if !set.Disabled {
			add(set.Outbound, fmt.Sprintf("第 %d 个规则集", i+1))
		}
	}
	if settings.DNSEgressMode == DNSEgressAdapter {
		add("nic_"+settings.DNSAdapterID, "指定 DNS 出口")
	}
	return refs
}

func planForStart(settings AppSettings, adapters []AdapterView, tun bool) (networkPlan, error) {
	if !tun {
		return compileNetwork(settings, adapters, false, "", nil)
	}
	alias, routeErr := systemDefaultDNSAdapterID()
	return compileNetwork(settings, adapters, true, alias, routeErr)
}

// compileNetwork has no OS side effects. The alias is sampled before takeover,
// while Windows still points at the physical default. An explicit DNS choice
// cannot move the self process bypass to a different link.
func compileNetwork(settings AppSettings, adapters []AdapterView, tun bool, alias string, routeErr error) (networkPlan, error) {
	var refs []networkplan.Reference
	if tun {
		refs = exitReferences(settings)
		if settings.DNSEgressMode == DNSEgressSystem {
			if routeErr != nil {
				return networkPlan{}, fmt.Errorf("读取 Windows 默认路由失败：%w", routeErr)
			}
			a, ok := adapterForSystemRoute(adapters, alias)
			if !ok {
				return networkPlan{}, fmt.Errorf("Windows 默认路由网卡 %q 不可用", alias)
			}
			refs = append(refs, networkplan.Reference{Target: "nic_" + a.ID, Label: "系统 DNS 出口"})
		}
	}
	p, err := networkplan.Compile(planLinks(adapters), refs, tun)
	if err != nil {
		return networkPlan{}, err
	}
	result := networkPlan{Plan: p}
	for _, a := range adapters {
		if a.Operational && (a.Selected || a.Allowed) && slices.Contains(p.Bindings, a.ID) {
			result.bindings = append(result.bindings, a)
		}
	}
	if err := validateAdapterSources(result.bindings); err != nil {
		return networkPlan{}, err
	}
	if !tun {
		return result, nil
	}
	rules := settings.RoutingRules
	if validMatchOrder(settings.RoutingMatchOrder) {
		rules = rulesWithMatchOrder(rules, settings.RoutingMatchOrder)
	}
	if result.rules, err = normalizeRulesStrict(rules); err != nil {
		return networkPlan{}, err
	}
	if err = validateDefaultOutbound(settings.DefaultOutbound, result.bindings); err != nil {
		return networkPlan{}, err
	}
	if err = validateRoutingOutbounds(result.rules, result.bindings); err != nil {
		return networkPlan{}, err
	}
	if err = validateRuleSetOutbounds(settings.RuleSets, result.bindings); err != nil {
		return networkPlan{}, err
	}
	result.bypass = resolveAutomaticTUNDNSEgress(poolMembers(result.bindings), nil, alias, routeErr)
	result.dns, err = resolveTUNDNSEgress(settings, result.bindings, result.rules, alias, routeErr)
	if err != nil {
		return networkPlan{}, err
	}
	return result, nil
}

func (p networkPlan) setChannels(payload map[string]any, features []string) error {
	if slices.Contains(features, "sparse_nic_channels") {
		payload["sparse_nic_channels"] = true
	} else {
		for _, required := range []string{networkplan.Wired, networkplan.Wireless} {
			if !slices.ContainsFunc(p.Channels, func(c networkplan.Channel) bool { return c.Name == required }) {
				return fmt.Errorf("当前 Core 要求同时存在有线和无线出口，请更新核心")
			}
		}
	}
	payload["channels"] = p.Channels
	return nil
}
