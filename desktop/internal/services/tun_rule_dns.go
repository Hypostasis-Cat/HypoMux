package services

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

type ruleDNSPlan struct {
	servers      []any
	resolveRules []any
	matchRules   []any
}

func tunDNSResolveStrategy(options tunConfigOptions) string {
	if options.IPv6Available && options.IPv4Unavailable {
		return "prefer_ipv6"
	}
	return "prefer_ipv4"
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
	usable := map[string]routing.Rule{}
	for _, rule := range ordered {
		if rule.Disabled || rule.DNSServer == "" || rule.MatchType == routing.MatchIP {
			continue
		}
		normalized, err := routing.NormalizeDNSServer(rule.DNSServer)
		if err != nil {
			return ruleDNSPlan{}, fmt.Errorf("规则 %s 的 DNS 服务器无效：%w", rule.Value, err)
		}
		if normalized == "" {
			continue
		}
		host, _, err := routing.DNSServerEndpoint(normalized)
		if err != nil {
			return ruleDNSPlan{}, fmt.Errorf("规则 %s 的 DNS 服务器无效：%w", rule.Value, err)
		}
		if (strings.TrimSpace(adapter.Address) != "" || strings.TrimSpace(adapter.SourceIPv6) != "") &&
			!usableTUNDNSAddress(adapter, host) {
			continue
		}
		usable[normalized] = rule
	}
	addresses := make([]string, 0, len(usable))
	for address := range usable {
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
	// Resolve actions are non-final and a later match overrides earlier
	// answers, so emit low-priority rules first and let the winning rule
	// resolve last.
	for index := len(ordered) - 1; index >= 0; index-- {
		rule := ordered[index]
		if rule.Disabled || rule.MatchType == routing.MatchIP {
			continue
		}
		queryType, err := routing.NormalizeDNSQueryType(rule.DNSQueryType)
		if err != nil {
			return ruleDNSPlan{}, fmt.Errorf("规则 %s 的 DNS 查询类型无效：%w", rule.Value, err)
		}
		tag := ""
		if rule.DNSServer != "" {
			normalized, err := routing.NormalizeDNSServer(rule.DNSServer)
			if err != nil {
				return ruleDNSPlan{}, fmt.Errorf("规则 %s 的 DNS 服务器无效：%w", rule.Value, err)
			}
			var ok bool
			tag, ok = tags[normalized]
			if !ok {
				continue
			}
		}
		if tag == "" && (queryType == "" || queryType == "both") {
			continue
		}
		match := map[string]any{}
		switch rule.MatchType {
		case routing.MatchDomain:
			value := strings.TrimPrefix(rule.Value, ".")
			match["domain"] = []string{value}
			match["domain_suffix"] = []string{"." + value}
		case routing.MatchProcess:
			match["process_name"] = []string{rule.Value}
		default:
			continue
		}
		plan.matchRules = append(plan.matchRules, match)
		resolve := make(map[string]any, len(match)+3)
		for key, value := range match {
			resolve[key] = value
		}
		resolve["action"] = "resolve"
		if tag != "" {
			resolve["server"] = tag
		} else if !pooled {
			resolve["server"] = "dns-local"
		}
		strategy := defaultStrategy
		switch queryType {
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
