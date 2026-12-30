package routing

import (
	"errors"
	"net/netip"
	"regexp"
	"strings"
)

// Lookup describes saved destination policy, not a live connection. No DNS,
// process lookup, runtime overrides or remote probes are involved.
type Lookup struct {
	Target   string            `json:"target"`
	Outbound string            `json:"outbound"`
	Manual   string            `json:"manual,omitempty"`
	Winner   string            `json:"winner,omitempty"`
	Matches  []SubscriptionHit `json:"matches"`
}

type SubscriptionHit struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Outbound string `json:"outbound"`
	Priority int    `json:"priority"`
}

func matchDestination(target string, addr netip.Addr, kind, value string) bool {
	if addr.IsValid() {
		if kind != "ip_cidr" {
			return false
		}
		if prefix, err := netip.ParsePrefix(value); err == nil {
			return prefix.Contains(addr)
		}
		ip, err := netip.ParseAddr(value)
		return err == nil && ip == addr
	}
	switch kind {
	case "domain":
		return strings.EqualFold(target, value)
	case "domain_suffix":
		suffix := strings.ToLower(value)
		if strings.HasPrefix(suffix, ".") {
			return strings.HasSuffix(target, suffix)
		}
		return target == suffix || strings.HasSuffix(target, "."+suffix)
	case "domain_keyword":
		return strings.Contains(target, value)
	case "domain_regex":
		ok, _ := regexp.MatchString(value, target)
		return ok
	}
	return false
}

func LookupDestination(target string, rules []Rule, live []RuleSet, payloads Sources, fallback string) (Lookup, error) {
	target = strings.TrimSpace(target)
	addr, err := netip.ParseAddr(target)
	if err != nil || addr.Zone() != "" {
		if strings.HasPrefix(target, ".") || strings.Contains(target, "*") {
			return Lookup{}, errors.New("请输入单个域名或 IP")
		}
		rule, err := normalizeRule(Rule{MatchType: MatchDomain, Value: target, Outbound: "direct"})
		if err != nil {
			return Lookup{}, err
		}
		target = rule.Value
	} else {
		addr = addr.Unmap()
		target = addr.String()
	}
	result := Lookup{Target: target, Outbound: fallback, Matches: []SubscriptionHit{}}
	manual := manualRoutingCandidates(rules)
	sortCandidates(manual)
	var exception Rule
	for _, candidate := range manual {
		if candidate.Disabled {
			continue
		}
		if (candidate.MatchType == MatchDomain && matchDestination(target, addr, "domain_suffix", candidate.Value)) ||
			(candidate.MatchType == MatchIP && matchDestination(target, addr, "ip_cidr", candidate.Value)) {
			exception = candidate.Rule
			result.Manual, result.Outbound = exception.Value, exception.Outbound
			break
		}
	}
	for _, set := range sortedExternalRuleSets(live) {
		if set.PendingDownload || set.Disabled {
			continue
		}
	found:
		for _, rule := range payloads[set.ID] {
			for _, kind := range entryKinds {
				for _, value := range rule[kind] {
					if !matchDestination(target, addr, kind, value) {
						continue
					}
					if len(result.Matches) == 0 && (exception.Value == "" || !manualAhead(exception, set)) {
						result.Winner, result.Outbound = set.ID, set.Outbound
					}
					result.Matches = append(result.Matches, SubscriptionHit{set.ID, set.Name, kind, value, set.Outbound, set.Priority})
					break found
				}
			}
		}
	}
	return result, nil
}
