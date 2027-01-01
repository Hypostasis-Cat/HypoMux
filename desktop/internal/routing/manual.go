package routing

import (
	"maps"
	"net/netip"
	"slices"
	"sort"
	"strings"
)

// Cache comparison keys once. Sorting and overlap checks both use these keys.
type routingCandidate struct {
	Rule
	key         string
	specificity int
	prefix      netip.Prefix
}

func manualRoutingCandidates(rules []Rule) []routingCandidate {
	candidates := make([]routingCandidate, len(rules))
	for i, r := range rules {
		c := routingCandidate{Rule: r, key: strings.ToLower(r.Value)}
		switch r.MatchType {
		case MatchDomain:
			c.key = strings.TrimPrefix(c.key, ".")
			c.specificity = strings.Count(c.key, ".")
		case MatchIP:
			c.prefix, _ = netip.ParsePrefix(r.Value)
			c.specificity = c.prefix.Bits()
		}
		candidates[i] = c
	}
	return candidates
}

// The first matching rule wins. Within a type and priority, child domains and
// narrower networks precede their parents, independent of file order.
func sortCandidates(candidates []routingCandidate) {
	rank := map[string]int{MatchProcess: 0, MatchDomain: 1, MatchIP: 2}
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if left.Priority != right.Priority {
			return left.Priority > right.Priority
		}
		if left.MatchType != right.MatchType {
			return rank[left.MatchType] < rank[right.MatchType]
		}
		if left.specificity != right.specificity {
			return left.specificity > right.specificity
		}
		leftWildcard := left.MatchType == MatchDomain && strings.Contains(left.key, "*")
		rightWildcard := right.MatchType == MatchDomain && strings.Contains(right.key, "*")
		if leftWildcard != rightWildcard {
			return !leftWildcard
		}
		return left.key < right.key
	})
}

// Normalized rules have unique (type, value) pairs. Two distinct values of the
// same type can only overlap if one is a domain or network ancestor of the other.
// Index both families before walking parents: an explicit priority can put the
// broader match first. Never charge every unrelated domain for every other one.
func overlappingRules(candidates []routingCandidate) map[int][]Rule {
	domains := map[string]int{}
	networks := map[netip.Prefix]int{}
	for i, c := range candidates {
		if c.Disabled {
			continue
		}
		switch c.MatchType {
		case MatchDomain:
			domains[c.key] = i
		case MatchIP:
			networks[c.prefix] = i
		}
	}
	except := map[int][]Rule{}
	seen := map[[2]int]bool{}
	record := func(i, j int) {
		if i == j || candidates[i].Outbound == candidates[j].Outbound {
			return
		}
		first, last := min(i, j), max(i, j)
		key := [2]int{first, last}
		if seen[key] {
			return
		}
		seen[key] = true
		except[last] = append(except[last], candidates[first].Rule)
	}
	for i, c := range candidates {
		if c.Disabled {
			continue
		}
		switch c.MatchType {
		case MatchDomain:
			if strings.Contains(c.key, "*") {
				for j, other := range candidates {
					if j == i || other.Disabled || other.MatchType != MatchDomain {
						continue
					}
					record(i, j)
				}
				continue
			}
			for name := c.key; ; {
				_, parent, ok := strings.Cut(name, ".")
				if !ok {
					break
				}
				if j, found := domains[parent]; found {
					record(i, j)
				}
				name = parent
			}
		case MatchIP:
			for bits := c.prefix.Bits() - 1; bits >= 0; bits-- {
				parent := netip.PrefixFrom(c.prefix.Addr(), bits).Masked()
				if j, found := networks[parent]; found {
					record(i, j)
				}
			}
		}
	}
	return except
}

// Values within one kind are alternatives. Keep the three kinds in separate
// headless rules: combining process and destination fields implies AND.
func headlessMatches(rules []Rule) []any {
	var processes, domains, suffixes, regexes, networks []string
	var byAddress map[string][]string
	for _, r := range rules {
		switch r.MatchType {
		case MatchProcess:
			// Keep the IP constraint in every copy of this match, including
			// priority exclusions in local rules and subscriptions. Otherwise
			// an application would lose its ordinary routes to unrelated IPs.
			if Remote(r.Outbound) && !DynamicTarget(r.RemoteTarget) {
				ip, _, _ := strings.Cut(r.RemoteTarget, ":")
				if byAddress == nil {
					byAddress = make(map[string][]string)
				}
				byAddress[ip] = append(byAddress[ip], r.Value)
				continue
			}
			processes = append(processes, r.Value)
		case MatchDomain:
			pattern := CompileDomainPattern(r.Value)
			domains = append(domains, pattern.Domains...)
			suffixes = append(suffixes, pattern.Suffixes...)
			regexes = append(regexes, pattern.Regexes...)
		case MatchIP:
			networks = append(networks, r.Value)
		}
	}
	var out []any
	if len(processes) > 0 {
		out = append(out, map[string]any{"process_name": processes})
	}
	if len(domains) > 0 || len(suffixes) > 0 {
		match := map[string]any{}
		if len(domains) > 0 {
			match["domain"] = domains
		}
		if len(suffixes) > 0 {
			match["domain_suffix"] = suffixes
		}
		out = append(out, match)
	}
	if len(regexes) > 0 {
		out = append(out, map[string]any{"domain_regex": regexes})
	}
	if len(networks) > 0 {
		out = append(out, map[string]any{"ip_cidr": networks})
	}
	for _, ip := range slices.Sorted(maps.Keys(byAddress)) {
		out = append(out, map[string]any{"ip_cidr": []string{ip + "/32"}, "process_name": byAddress[ip]})
	}
	return out
}

// Distribute a shared exclusion once over the union of its alternatives.
func excluding(matches, exclusions []any) []any {
	if len(matches) == 0 || len(exclusions) == 0 {
		return matches
	}
	base := matches[0]
	if len(matches) > 1 {
		base = map[string]any{"type": "logical", "mode": "or", "rules": matches}
	}
	return []any{map[string]any{
		"type": "logical", "mode": "and", "rules": []any{
			base,
			map[string]any{"type": "logical", "mode": "or", "rules": exclusions, "invert": true},
		},
	}}
}

func buildSingBoxSourceRules(candidates []routingCandidate, overlaps map[int][]Rule, binding singBoxRuleSetBinding) []any {
	scope := binding.Scope
	if scope == ruleSetScopeEarlyIP || scope == ruleSetScopeCustomIP {
		scope = MatchIP
	}
	result := []any{}
	// Only strictly higher priorities in *other* scopes need exclusions. At
	// equal priority the pinned process/domain/IP reference order breaks ties.
	// Share those exceptions for a whole priority, but keep same-type carve-outs
	// local to their own rule (A -> B -> A must still allow the inner A).
	var higher, plain []Rule
	var nested []any
	flush := func() {
		if len(plain) == 0 && len(nested) == 0 {
			return
		}
		matches := append(headlessMatches(plain), nested...)
		result = append(result, excluding(matches, headlessMatches(higher))...)
		plain = plain[:0]
		nested = nested[:0]
	}
	priority, ahead := -1, 0
	for i, c := range candidates {
		if c.Disabled || c.Outbound != binding.Outbound || c.MatchType != scope {
			continue
		}
		if binding.Scope == ruleSetScopeCustomIP && c.Priority == 0 {
			break
		}
		if c.Priority != priority {
			flush()
			priority = c.Priority
			for ahead < i && candidates[ahead].Priority > priority {
				earlier := candidates[ahead]
				if !earlier.Disabled && earlier.Outbound != binding.Outbound && earlier.MatchType != scope {
					higher = append(higher, earlier.Rule)
				}
				ahead++
			}
		}
		if exc := overlaps[i]; len(exc) > 0 {
			nested = append(nested, excluding(headlessMatches([]Rule{c.Rule}), headlessMatches(exc))...)
		} else {
			plain = append(plain, c.Rule)
		}
	}
	flush()
	return result
}
