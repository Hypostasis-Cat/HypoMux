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
	match     map[string]any
	address   string
	queryType string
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
		value := strings.TrimPrefix(rule.Value, ".")
		return map[string]any{
			"domain":        []string{value},
			"domain_suffix": []string{"." + value},
		}, true
	case routing.MatchProcess:
		return map[string]any{"process_name": []string{rule.Value}}, true
	default:
		return nil, false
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
		if address == "" && (queryType == "" || queryType == "both") {
			continue
		}
		match, ok := ruleDNSMatch(rule)
		if !ok {
			continue
		}
		entries = append(entries, ruleDNSResolveEntry{match: match, address: address, queryType: queryType})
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
	// Rules are ordered from highest to lowest priority. Each lower-priority
	// resolve condition excludes every higher-priority match so sing-box only
	// queries the highest applicable DNS server.
	for index, entry := range entries {
		plan.matchRules = append(plan.matchRules, entry.match)
		resolve := map[string]any{}
		if index == 0 {
			for key, value := range entry.match {
				resolve[key] = value
			}
		} else {
			exclusions := make([]any, 0, index)
			for _, higher := range entries[:index] {
				exclusions = append(exclusions, higher.match)
			}
			resolve["type"] = "logical"
			resolve["mode"] = "and"
			resolve["rules"] = []any{
				entry.match,
				map[string]any{"type": "logical", "mode": "or", "rules": exclusions, "invert": true},
			}
		}
		resolve["action"] = "resolve"
		if entry.address != "" {
			resolve["server"] = tags[entry.address]
		} else if !pooled {
			resolve["server"] = "dns-local"
		}
		strategy := defaultStrategy
		switch entry.queryType {
		case "A":
			strategy = "ipv4_only"
		case "AAAA":
			strategy = "ipv6_only"
		}
		resolve["strategy"] = strategy
		plan.resolveRules = append(plan.resolveRules, resolve)
	}
	return plan, nil
}
