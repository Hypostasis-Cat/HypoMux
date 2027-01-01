package services

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// errRuleDNSUnavailable marks a rule DNS server that cannot be reached from
// the current DNS egress. Primary configuration must fail loudly, while the
// optional IPv4 retry configuration may be skipped instead of blocking startup.
var errRuleDNSUnavailable = errors.New("rule DNS server unavailable for current DNS egress")

type ruleDNSUnavailableError struct {
	rule, server, outlet string
}

func (e *ruleDNSUnavailableError) Error() string {
	return fmt.Sprintf("规则 %s 指定的 DNS 服务器 %s 无法通过当前 DNS 出口（%s）访问，地址族不匹配，未应用；请改用当前出口可用的 DNS 服务器，或清空规则 DNS 以使用默认 DNS", e.rule, e.server, e.outlet)
}

func (e *ruleDNSUnavailableError) Unwrap() error {
	return errRuleDNSUnavailable
}

type ruleDNSPlan struct {
	servers      []any
	resolveRules []any
	matchRules   []any
}

type ruleDNSResolveEntry struct {
	rule      routing.Rule
	match     map[string]any
	address   string
	queryType string
}

type ruleDNSPolicy struct {
	address   string
	queryType string
}

type ruleDNSResolveGroup struct {
	policy  ruleDNSPolicy
	entries []ruleDNSResolveEntry
}

func tunDNSResolveStrategy(options tunConfigOptions) string {
	if options.IPv6Available && options.IPv4Unavailable {
		return "prefer_ipv6"
	}
	return "prefer_ipv4"
}

func ruleDNSMatch(rule routing.Rule) (map[string]any, bool) {
	switch rule.MatchType {
	case routing.MatchDomain:
		pattern := routing.CompileDomainPattern(rule.Value)
		match := map[string]any{}
		if len(pattern.Domains) > 0 {
			match["domain"] = pattern.Domains
		}
		if len(pattern.Suffixes) > 0 {
			match["domain_suffix"] = pattern.Suffixes
		}
		if len(pattern.Regexes) > 0 {
			match["domain_regex"] = pattern.Regexes
		}
		return match, len(match) > 0
	case routing.MatchProcess:
		return map[string]any{"process_name": []string{rule.Value}}, true
	default:
		return nil, false
	}
}

func ruleDNSOverlaps(left, right routing.Rule) bool {
	if left.MatchType == routing.MatchProcess && right.MatchType == routing.MatchProcess {
		return strings.EqualFold(left.Value, right.Value)
	}
	if left.MatchType == routing.MatchDomain && right.MatchType == routing.MatchDomain {
		return routing.DomainRulesOverlap(left.Value, right.Value)
	}
	// A process and a domain condition are combined with AND at runtime, so
	// every process match can overlap every domain match.
	return left.MatchType == routing.MatchProcess || left.MatchType == routing.MatchDomain
}

func combinedRuleDNSMatch(matches []map[string]any) map[string]any {
	if len(matches) == 1 {
		return matches[0]
	}
	var processes, domains, regexes map[string][]string
	for _, match := range matches {
		for key, raw := range match {
			values, ok := raw.([]string)
			if !ok || key == "type" || key == "mode" || key == "rules" || key == "invert" {
				continue
			}
			var target map[string][]string
			switch key {
			case "process_name":
				if processes == nil {
					processes = map[string][]string{}
				}
				target = processes
			case "domain_regex":
				if regexes == nil {
					regexes = map[string][]string{}
				}
				target = regexes
			default:
				if domains == nil {
					domains = map[string][]string{}
				}
				target = domains
			}
			target[key] = append(target[key], values...)
		}
	}
	build := func(fields map[string][]string) map[string]any {
		result := make(map[string]any, len(fields))
		for key, values := range fields {
			sort.Strings(values)
			values = compactStrings(values)
			if len(values) > 0 {
				result[key] = values
			}
		}
		return result
	}
	rules := make([]any, 0, 3)
	if processes != nil {
		rules = append(rules, build(processes))
	}
	if domains != nil {
		rules = append(rules, build(domains))
	}
	if regexes != nil {
		rules = append(rules, build(regexes))
	}
	if len(rules) == 1 {
		return rules[0].(map[string]any)
	}
	return map[string]any{"type": "logical", "mode": "or", "rules": rules}
}

func compactStrings(values []string) []string {
	if len(values) < 2 {
		return values
	}
	result := values[:1]
	for _, value := range values[1:] {
		if value != result[len(result)-1] {
			result = append(result, value)
		}
	}
	return result
}

func applyRuleDNSMatch(resolve, match map[string]any) {
	if match["type"] == "logical" {
		resolve["type"] = match["type"]
		resolve["mode"] = match["mode"]
		resolve["rules"] = match["rules"]
		return
	}
	for key, value := range match {
		resolve[key] = value
	}
}

// buildRuleDNS materializes per-rule DNS servers and the route resolve actions
// that select them. Explicit rule servers stay bound to the configured DNS
// egress adapter, matching the ordinary resolver pool.
func buildRuleDNS(
	rules []routing.Rule,
	adapter AdapterView,
	options tunConfigOptions,
) (ruleDNSPlan, error) {
	adapter = options.dnsBinding(adapter)
	ordered := rules
	if normalized, err := routing.NormalizeStrict(rules); err == nil {
		ordered = normalized
	}
	entries := make([]ruleDNSResolveEntry, 0, len(ordered))
	addressesSet := map[string]struct{}{}
	for _, rule := range ordered {
		if rule.Disabled || rule.MatchType == routing.MatchIP {
			continue
		}
		queryType, err := routing.NormalizeDNSQueryType(rule.DNSQueryType)
		if err != nil {
			return ruleDNSPlan{}, fmt.Errorf("规则 %s 的 DNS 查询类型无效：%w", rule.Value, err)
		}
		address := ""
		if rule.DNSServer != "" {
			normalized, err := routing.NormalizeDNSServer(rule.DNSServer)
			if err != nil {
				return ruleDNSPlan{}, fmt.Errorf("规则 %s 的 DNS 服务器无效：%w", rule.Value, err)
			}
			if normalized != "" {
				host, _, err := routing.DNSServerEndpoint(normalized)
				if err != nil {
					return ruleDNSPlan{}, fmt.Errorf("规则 %s 的 DNS 服务器无效：%w", rule.Value, err)
				}
				if (strings.TrimSpace(adapter.Address) != "" || strings.TrimSpace(adapter.SourceIPv6) != "") &&
					!usableTUNDNSAddress(adapter, host) {
					outlet := strings.TrimSpace(adapter.Name)
					if outlet == "" {
						outlet = "未绑定网卡"
					}
					return ruleDNSPlan{}, &ruleDNSUnavailableError{rule: rule.Value, server: normalized, outlet: outlet}
				}
				address = normalized
			}
		}
		if queryType == "" {
			queryType = "both"
		}
		if address == "" && queryType == "both" {
			continue
		}
		match, ok := ruleDNSMatch(rule)
		if !ok {
			continue
		}
		entries = append(entries, ruleDNSResolveEntry{rule: rule, match: match, address: address, queryType: queryType})
		if address != "" {
			addressesSet[address] = struct{}{}
		}
	}
	addresses := make([]string, 0, len(addressesSet))
	for address := range addressesSet {
		addresses = append(addresses, address)
	}
	sort.Strings(addresses)
	tags := make(map[string]string, len(addresses))
	plan := ruleDNSPlan{servers: make([]any, 0, len(addresses))}
	for index, address := range addresses {
		tag := fmt.Sprintf("dns-rule-%d", index)
		tags[address] = tag
		host, port, err := routing.DNSServerEndpoint(address)
		if err != nil {
			return ruleDNSPlan{}, err
		}
		server := map[string]any{
			"type": "udp", "tag": tag, "server": host, "server_port": port,
		}
		if strings.TrimSpace(adapter.Name) != "" {
			server["bind_interface"] = adapter.Name
		}
		if strings.TrimSpace(adapter.Address) != "" {
			server["inet4_bind_address"] = adapter.Address
		}
		if strings.TrimSpace(adapter.SourceIPv6) != "" {
			server["inet6_bind_address"] = adapter.SourceIPv6
		}
		plan.servers = append(plan.servers, server)
	}
	defaultStrategy := tunDNSResolveStrategy(options)
	pooled := len(options.DNSUpstreams) > 0
	// Rules are ordered from highest to lowest priority. Merge adjacent rules
	// with the same DNS policy so a long list of unrelated domains stays
	// compact, while still keeping priority between different policies. Each
	// group only excludes higher-priority groups that can actually overlap it.
	groups := make([]ruleDNSResolveGroup, 0, len(entries))
	for _, entry := range entries {
		policy := ruleDNSPolicy{address: entry.address, queryType: entry.queryType}
		if len(groups) > 0 && groups[len(groups)-1].policy == policy {
			groups[len(groups)-1].entries = append(groups[len(groups)-1].entries, entry)
			continue
		}
		groups = append(groups, ruleDNSResolveGroup{policy: policy, entries: []ruleDNSResolveEntry{entry}})
	}
	var earlier []ruleDNSResolveEntry
	for _, group := range groups {
		matches := make([]map[string]any, 0, len(group.entries))
		for _, entry := range group.entries {
			matches = append(matches, entry.match)
		}
		base := combinedRuleDNSMatch(matches)
		plan.matchRules = append(plan.matchRules, base)

		exclusionMatches := make([]map[string]any, 0)
		for _, higher := range earlier {
			if higher.address == group.policy.address && higher.queryType == group.policy.queryType {
				continue
			}
			for _, entry := range group.entries {
				if ruleDNSOverlaps(entry.rule, higher.rule) {
					exclusionMatches = append(exclusionMatches, higher.match)
					break
				}
			}
		}
		resolve := map[string]any{}
		if len(exclusionMatches) == 0 {
			applyRuleDNSMatch(resolve, base)
		} else {
			resolve["type"] = "logical"
			resolve["mode"] = "and"
			resolve["rules"] = []any{
				base,
				map[string]any{
					"type": "logical", "mode": "or", "invert": true,
					"rules": []any{combinedRuleDNSMatch(exclusionMatches)},
				},
			}
		}
		resolve["action"] = "resolve"
		if group.policy.address != "" {
			resolve["server"] = tags[group.policy.address]
		} else if !pooled {
			resolve["server"] = "dns-local"
		}
		strategy := defaultStrategy
		switch group.policy.queryType {
		case "A":
			strategy = "ipv4_only"
		case "AAAA":
			strategy = "ipv6_only"
		}
		resolve["strategy"] = strategy
		plan.resolveRules = append(plan.resolveRules, resolve)
		earlier = append(earlier, group.entries...)
	}
	return plan, nil
}
