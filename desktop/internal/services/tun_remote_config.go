package services

import (
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// v1/v2 remote domains and v2 process rules reject IPv6 destinations.
// Fixed process rules already include an IPv4 /32, like IP rules they do not
// reserve any IPv6 traffic. A usable IPv6 address on an unselected interface
// still lets Windows bypass an IPv4-only TUN, even with only IPv4 egresses.
func (p networkPlan) remoteIPv6Guard(addresses func() ([]net.Addr, error)) (bool, error) {
	if p.cloudDefault || p.defaultProxy != "" || routing.HasProxy(p.rules) {
		return true, nil
	}
	// A v3 gateway supplies IPv6 egress even when every physical source
	// is IPv4-only. Capture IPv6 for dual-stack scopes independently of
	// the physical DNS binding and never disable it during fallback.
	for _, r := range p.rules {
		if !r.Disabled && routing.Remote(r.Outbound) && r.RemoteTarget == routing.DualTarget &&
			(r.MatchType != routing.MatchIP || strings.Contains(r.Value, ":")) {
			return true, nil
		}
	}
	if !slices.ContainsFunc(p.rules, func(r routing.Rule) bool {
		return !r.Disabled && routing.Remote(r.Outbound) &&
			(r.MatchType == routing.MatchDomain || (r.MatchType == routing.MatchProcess && r.RemoteTarget == routing.PublicTarget))
	}) {
		return false, nil
	}
	if selectedAdaptersHaveIPv6(p.bindings) {
		return true, nil
	}
	all, err := addresses()
	if err != nil {
		return false, fmt.Errorf("无法确认云端网关规则是否需要接管 IPv6：%w", err)
	}
	for _, addr := range all {
		var ip net.IP
		switch v := addr.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr: // Windows also enumerates anycast addresses.
			ip = v.IP
		}
		if ip.To16() == nil {
			return false, fmt.Errorf("检查云端网关 IPv6 路由时遇到无效网卡地址")
		}
		if ip.To4() == nil && ip.IsGlobalUnicast() {
			return true, nil
		}
	}
	return false, nil
}

// Route exclusions are evaluated by the OS, before sing-box. A bootstrap
// resolver using the same IP would otherwise bypass the pinned exit.
func checkRemoteExclusions(targets map[string]string, exclusions []string) error {
	for id, target := range targets {
		if routing.DynamicTarget(target) {
			continue
		}
		dst, err := netip.ParseAddrPort(target)
		if err != nil {
			return fmt.Errorf("多路径出口 %s 的目标无效", id)
		}
		for _, cidr := range exclusions {
			p, err := netip.ParsePrefix(cidr)
			if err != nil || p.Contains(dst.Addr()) {
				return fmt.Errorf("多路径出口 %s 的目标与 TUN 路由排除项冲突，请检查 DNS 服务器地址", id)
			}
		}
	}
	return nil
}

// A DNS bootstrap route is an OS-wide bypass for *every* application and
// port at that IP. Keep protected families under TUN and rely on the
// bound DNS sockets and self-process bypass. Preserve discovery exclusions.
func (o tunConfigOptions) remoteDNSExclusions(bootstrap []string) []string {
	public := o.ProxyActive
	for _, target := range o.RemoteTargets {
		if routing.DynamicTarget(target) {
			public = true
			break
		}
	}
	if !public && !o.GuardRemoteIPv6 {
		return bootstrap
	}
	return slices.DeleteFunc(bootstrap, func(s string) bool {
		p, err := netip.ParsePrefix(s)
		return err == nil && ((public && p.Addr().Is4()) || (o.GuardRemoteIPv6 && p.Addr().Is6()))
	})
}

// Check the full bijection before emitting the first credential or watched
// file. A partially ready group must not silently inherit route.final.
func remoteSOCKS(rules []routing.Rule, targets map[string]string, proxies map[string]engineclient.MultipathProxy, fallback string) ([]any, error) {
	var out []any
	seen := map[string]bool{}
	if routing.Remote(fallback) {
		if targets[fallback] != routing.DualTarget {
			return nil, fmt.Errorf("全局默认云端出口缺少双栈授权")
		}
		seen[fallback] = true
	}
	for _, r := range rules {
		if r.Disabled || !strings.HasPrefix(r.Outbound, "remote_") {
			continue
		}
		if !routing.Remote(r.Outbound) || routing.ValidateOutbounds([]routing.Rule{r}, nil, targets) != nil {
			return nil, fmt.Errorf("多路径分流规则与配对目标不一致")
		}
		seen[r.Outbound] = true
	}
	if len(seen) != len(targets) || len(seen) != len(proxies) {
		return nil, fmt.Errorf("多路径出口与监听器数量不一致")
	}
	for _, id := range slices.Sorted(maps.Keys(seen)) {
		p := proxies[id]
		if !p.Valid() {
			return nil, fmt.Errorf("多路径出口 %s 未提供安全的本机认证地址", id)
		}
		addr := netip.MustParseAddrPort(p.Address)
		obj := socksOutbound(id, int(addr.Port()))
		obj["username"], obj["password"] = p.User, p.Password
		if !routing.DynamicTarget(targets[id]) {
			obj["network"] = "tcp"
		}
		out = append(out, obj)
	}
	return out, nil
}

// Keep the compiler's ordering and priority carve-outs. The guard must be
// a logical AND: sing-box ORs address predicates in a single default rule.
// Reject all remaining matches before any local fallback can take them.
func guardPinnedRules(plan routing.Plan, targets map[string]string, fallback string, proxyUDP map[string]string) ([]any, error) {
	rules := plan.UserRouteRules
	if len(targets) == 0 && len(plan.PinnedScopes) == 0 && !plan.LiveProxies {
		return rules, nil
	}
	out := make([]any, 0, len(rules)+2*len(plan.PinnedScopes))
	used := map[string]bool{}
	if routing.Remote(fallback) {
		used[fallback] = true
	}
	seen := map[string]bool{}
	var guards []any
	for _, raw := range rules {
		ref, _ := raw.(map[string]any)
		id, _ := ref["outbound"].(string)
		proxy := routing.ProxyID(id) != ""
		if !routing.Remote(id) && !proxy {
			out = append(out, raw)
			continue
		}
		tags, _ := ref["rule_set"].([]string)
		// A live slot uses one immutable authenticated relay for TCP and UDP.
		// Its watched rule-set is the scope. The relay rejects unsupported
		// transports and unassigned slots without consulting route.final.
		if plan.LiveProxies && proxy && len(tags) == 1 && proxyUDP[id] == id {
			out = append(out, map[string]any{"rule_set": tags, "outbound": id, "network": []string{"tcp", "udp"}, "udp_connect": true},
				map[string]any{"rule_set": tags, "action": "reject"})
			continue
		}
		if (!proxy && targets[id] == "") || len(tags) != 1 || seen[tags[0]] || plan.PinnedScopes[tags[0]] == nil {
			return nil, fmt.Errorf("多路径目标缺失或重复")
		}
		scope := plan.PinnedScopes[tags[0]]
		seen[tags[0]] = true
		if !proxy {
			used[id] = true
		}
		guards = append(guards, scope)
		match := map[string]any{"rule_set": tags}
		route := map[string]any{"type": "logical", "mode": "and", "action": "route", "outbound": id}
		if proxy {
			// Bind each UDP flow to one peer. The adjacent reject keeps UDP
			// off the default route for HTTP CONNECT and TCP-only SOCKS5.
			transport := map[string]any{"network": "tcp"}
			if udp := proxyUDP[id]; udp != "" && udp != id {
				out = append(out, map[string]any{
					"type": "logical", "mode": "and", "action": "route", "outbound": udp,
					"udp_connect": true, "rules": []any{match, scope, map[string]any{"network": "udp"}},
				})
			} else if udp == id {
				route["udp_connect"] = true
				transport["network"] = []string{"tcp", "udp"}
			}
			route["rules"] = []any{match, scope, transport}
		} else if routing.DynamicTarget(targets[id]) {
			// Constrain each UDP association to the resolved IP peer.
			// Both Core and the server enforce the public-address policy.
			families := []string{"0.0.0.0/0"}
			if targets[id] == routing.DualTarget {
				families = append(families, "::/0")
			}
			route["udp_connect"] = true
			route["rules"] = []any{match, scope, map[string]any{
				"ip_cidr": families, "network": []string{"tcp", "udp"},
			}}
		} else {
			dest, err := netip.ParseAddrPort(targets[id])
			if err != nil || !dest.Addr().Is4() || dest.Port() == 0 {
				return nil, fmt.Errorf("多路径目标无效")
			}
			route["override_address"] = dest.Addr().String()
			route["rules"] = []any{match, scope, map[string]any{
				"ip_cidr": []string{dest.Addr().String() + "/32"}, "port": []int{int(dest.Port())}, "network": "tcp",
			}}
		}
		out = append(out, route, map[string]any{
			"type": "logical", "mode": "and", "rules": []any{match, scope}, "action": "reject",
		})
	}
	if len(used) != len(targets) || len(seen) != len(plan.PinnedScopes) {
		return nil, fmt.Errorf("多路径出口缺少引用规则")
	}
	if plan.ProxyGuard != "" {
		out = append(out, map[string]any{"rule_set": []string{plan.ProxyGuard}, "action": "reject"})
	}
	if len(guards) == 0 {
		// A global exit may be the only listener. There is no mutable
		// rule-set scope for the default, nor anything to guard here.
		return out, nil
	}
	// Protect only the original scope on a transient miss. A process guard
	// must never reserve the address for all applications, or vice versa.
	return append(out, map[string]any{"type": "logical", "mode": "or", "rules": guards, "action": "reject"}), nil
}
