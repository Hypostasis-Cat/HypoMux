package services

import (
	"fmt"
	"slices"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/mpcatalog"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// One immutable inventory feeds preflight, route validation and Core startup.
// Only the OS supplies interface names, addresses and family-specific indexes.
type networkPlan struct {
	networkplan.Plan
	bindings      []AdapterView
	rules         []routing.Rule
	remote        map[string]string
	approvedSlots map[string]string
	cloudDefault  bool
	defaultProxy  string
	remoteDigest  string
	dns, bypass   tunDNSEgressDecision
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

func planForStart(settings config.Profile, adapters []AdapterView, tun bool) (networkPlan, error) {
	if !tun {
		return compileNetwork(settings, adapters, false, "", nil)
	}
	alias, routeErr := systemDefaultDNSAdapterID()
	var targets, slots map[string]string
	var digest string
	if routing.Remote(settings.DefaultOutbound) || mpcatalog.Referenced(settings.RoutingRules) {
		targets, slots, digest = mpcatalog.SnapshotWithSlots(settingsDirectory(), adapters)
	}
	p, err := compileWithTargets(settings, adapters, true, alias, routeErr, targets)
	p.remoteDigest = digest
	for exit := range slots {
		if _, used := p.remote[exit]; !used {
			delete(slots, exit)
		}
	}
	p.approvedSlots = slots
	return p, err
}

// compileNetwork has no OS side effects. The alias is sampled before takeover,
// while Windows still points at the physical default. An explicit DNS choice
// cannot move the self process bypass to a different link.
func compileNetwork(settings config.Profile, inventory []AdapterView, tun bool, alias string, routeErr error) (networkPlan, error) {
	return compileWithTargets(settings, inventory, tun, alias, routeErr, nil)
}

func compileWithTargets(settings config.Profile, inventory []AdapterView, tun bool, alias string, routeErr error, targets map[string]string) (networkPlan, error) {
	var refs []networkplan.Reference
	if tun {
		refs = config.ExitReferences(settings)
		if settings.DNSEgressMode == config.DNSEgressSystem {
			if routeErr != nil {
				return networkPlan{}, fmt.Errorf("读取 Windows 默认路由失败：%w", routeErr)
			}
			a, ok := adapterForSystemRoute(inventory, alias)
			if !ok {
				return networkPlan{}, fmt.Errorf("Windows 默认路由网卡 %q 不可用", alias)
			}
			refs = append(refs, networkplan.Reference{Target: "nic_" + a.ID, Label: "系统 DNS 出口"})
		}
	}
	p, err := networkplan.Compile(routing.Links(inventory), refs, tun)
	if err != nil {
		return networkPlan{}, err
	}
	result := networkPlan{Plan: p}
	for _, a := range inventory {
		if a.Operational && (a.Selected || a.Allowed) && slices.Contains(p.Bindings, a.ID) {
			result.bindings = append(result.bindings, a)
		}
	}
	if err := adapters.ValidateSources(result.bindings); err != nil {
		return networkPlan{}, err
	}
	if !tun {
		return result, nil
	}
	rules := settings.RoutingRules
	if routing.ValidMatchOrder(settings.RoutingMatchOrder) {
		rules = routing.WithMatchOrder(rules, settings.RoutingMatchOrder)
	}
	if result.rules, err = routing.NormalizeStrict(rules); err != nil {
		return networkPlan{}, err
	}
	if err = config.ValidateDefaultOutbound(settings.DefaultOutbound, result.bindings, targets); err != nil {
		return networkPlan{}, err
	}
	if routing.Remote(settings.DefaultOutbound) {
		if err := settings.Local.Validate(settings.DefaultOutbound); err != nil {
			return networkPlan{}, err
		}
		result.cloudDefault = true
		result.remote = map[string]string{settings.DefaultOutbound: routing.DualTarget}
	}
	if routing.ProxyID(settings.DefaultOutbound) != "" {
		if err := settings.Local.Validate(settings.DefaultOutbound); err != nil {
			return networkPlan{}, err
		}
		result.defaultProxy = settings.DefaultOutbound
	}
	if err = routing.ValidateProxies(routing.ProxyBindings(result.rules, result.defaultProxy), settings.ProxyServers); err != nil {
		return networkPlan{}, err
	}
	if err = routing.ValidateOutbounds(result.rules, result.bindings, targets); err != nil {
		return networkPlan{}, err
	}
	for _, rule := range result.rules {
		if rule.Disabled || !routing.Remote(rule.Outbound) {
			continue
		}
		if result.remote == nil {
			result.remote = make(map[string]string)
		}
		result.remote[rule.Outbound] = targets[rule.Outbound]
	}
	if err = routing.ValidateRuleSetOutbounds(settings.RuleSets, result.bindings); err != nil {
		return networkPlan{}, err
	}
	result.bypass = resolveAutomaticTUNDNSEgress(poolMembers(result.bindings), nil, "", alias, routeErr)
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
