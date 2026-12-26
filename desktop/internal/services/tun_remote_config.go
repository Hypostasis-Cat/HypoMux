package services

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// Route exclusions are evaluated by the OS, before sing-box. A bootstrap
// resolver using the same IP would otherwise bypass the pinned exit.
func checkRemoteExclusions(targets map[string]string, exclusions []string) error {
	for id, target := range targets {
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

// Check the full bijection before emitting the first credential or watched
// file. A partially ready group must not silently inherit route.final.
func remoteSOCKS(rules []routing.Rule, targets map[string]string, proxies map[string]engineclient.MultipathProxy) ([]any, error) {
	var out []any
	seen := map[string]bool{}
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
		obj["network"], obj["username"], obj["password"] = "tcp", p.User, p.Password
		out = append(out, obj)
	}
	return out, nil
}

// Keep the compiler's ordering and priority carve-outs. The guard must be
// a logical AND: sing-box ORs address predicates in a single default rule.
// Reject all remaining matches before any local fallback can take them.
func guardRemoteRules(plan routing.Plan, targets map[string]string) ([]any, error) {
	rules := plan.UserRouteRules
	if len(targets) == 0 && len(plan.RemoteScopes) == 0 {
		return rules, nil
	}
	out := make([]any, 0, len(rules)+2*len(plan.RemoteScopes))
	used := map[string]bool{}
	seen := map[string]bool{}
	var guards []any
	for _, raw := range rules {
		ref, _ := raw.(map[string]any)
		id, _ := ref["outbound"].(string)
		if !routing.Remote(id) {
			out = append(out, raw)
			continue
		}
		dest, err := netip.ParseAddrPort(targets[id])
		tags, _ := ref["rule_set"].([]string)
		if err != nil || !dest.Addr().Is4() || dest.Port() == 0 || len(tags) != 1 || seen[tags[0]] || plan.RemoteScopes[tags[0]] == nil {
			return nil, fmt.Errorf("多路径目标缺失或重复")
		}
		scope := plan.RemoteScopes[tags[0]]
		seen[tags[0]] = true
		used[id] = true
		guards = append(guards, scope)
		match := map[string]any{"rule_set": tags}
		exact := map[string]any{"ip_cidr": []string{dest.Addr().String() + "/32"}, "port": []int{int(dest.Port())}, "network": "tcp"}
		out = append(out, map[string]any{
			"type": "logical", "mode": "and", "rules": []any{match, scope, exact},
			"action": "route", "outbound": id, "override_address": dest.Addr().String(),
		}, map[string]any{
			"type": "logical", "mode": "and", "rules": []any{match, scope}, "action": "reject",
		})
	}
	if len(used) != len(targets) || len(seen) != len(plan.RemoteScopes) || len(guards) == 0 {
		return nil, fmt.Errorf("多路径出口缺少引用规则")
	}
	// Protect only the original scope on a transient miss. A process guard
	// must never reserve the address for all applications, or vice versa.
	return append(out, map[string]any{"type": "logical", "mode": "or", "rules": guards, "action": "reject"}), nil
}
