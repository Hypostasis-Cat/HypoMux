package routing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

const (
	ManifestName    = "sing-box-rule-sets.json"
	ManifestVersion = 3
	RuleSetVersion  = 3

	ruleSetScopeCustomIP = "custom-ip"
	ruleSetScopeEarlyIP  = "early-ip"
	ScopeProcess         = "process"
	ScopeDomain          = "domain"
	ScopeIP              = "ip"
)

type Manifest struct {
	Version        int               `json:"version"`
	Outbounds      []string          `json:"outbounds"`
	UsesFakeIP     bool              `json:"uses_fakeip"`
	CustomPriority bool              `json:"custom_priority"`
	RemoteRules    []Rule            `json:"remote_rules,omitempty"`
	RuleDNS        []Rule            `json:"rule_dns,omitempty"`
	ProxyDigest    string            `json:"proxy_sha256,omitempty"`
	ProxySlots     map[string]string `json:"proxy_slots,omitempty"`
	ProxySession   string            `json:"proxy_session,omitempty"`
	DefaultProxy   string            `json:"default_proxy,omitempty"`
	PlanDigest     string            `json:"remote_plan_sha256,omitempty"`
	// ExternalSets lists the external rule-sets the pinned main configuration
	// declares route rules for. A refresh may only recompose these, because the
	// main configuration is not rewritten while the engine runs.
	ExternalSets []Declaration `json:"external_sets,omitempty"`
	// Older manifests have only tag-sorted declarations. Without the actual
	// first-match order a refresh must still materialize all higher sets.
	ExternalOrder []string `json:"external_order,omitempty"`
}

type File struct {
	Path string
	Data []byte
	Mode fs.FileMode
}

type singBoxRuleSetBinding struct {
	Scope    string
	Outbound string
	Tag      string
	Path     string
}

type Plan struct {
	LiveProxies        bool
	ProxyGuard         string
	UsesFakeIP         bool
	Definitions        []any
	EarlyRouteRules    []any
	UserRouteRules     []any
	ExternalRouteRules []any
	PriorityRuleSets   []string
	// Indexed by the watched set tag. Remains fixed until the next start,
	// independently of any edits to priorities in the watched files.
	PinnedScopes map[string]map[string]any
}

func externalRanks(external []RuleSet, pinned *Manifest) ([]string, map[string]int) {
	order := make([]string, 0, len(external))
	ids := make(map[string]string, len(external))
	for _, set := range external {
		tag, _ := BindingPath("", set)
		order = append(order, tag)
		ids[tag] = set.ID
	}
	if pinned != nil {
		order = pinned.ExternalOrder
	}
	ranks := make(map[string]int, len(order))
	for i, tag := range order {
		if id, ok := ids[tag]; ok {
			ranks[id] = i
		}
	}

	return order, ranks
}

func copiesHigher(set, other RuleSet, pinnedRank map[string]int) bool {
	// The main configuration already tests earlier references first.
	// Only a hot reordering needs concrete copies. A manual-first set
	// also protects its exceptions from lower, non-manual-first lists.
	if !other.ManualFirst || set.ManualFirst {
		if other.Outbound == set.Outbound && other.ManualFirst == set.ManualFirst {
			return false
		}
		if a, ok := pinnedRank[other.ID]; ok {
			if b, known := pinnedRank[set.ID]; known && a < b {
				return false
			}
		}
	}

	return true
}

// CompileSourceChange is used only with a verified receipt for identical
// declarations, manual rules, proxies and all other sources. A changed list
// also affects every watch file that materializes an exclusion from it.
func CompileSourceChange(directory string, rules []Rule, live []RuleSet, payloads Sources, pinned Manifest, id string) ([]File, error) {
	external := sortedExternalRuleSets(live)
	index := slices.IndexFunc(external, func(s RuleSet) bool { return s.ID == id })
	if index < 0 {
		return nil, fmt.Errorf("更新的订阅未加载")
	}
	_, ranks := externalRanks(external, &pinned)
	manual := manualRoutingCandidates(rules)
	sortCandidates(manual)
	files := []File{}
	for i := index; i < len(external); i++ {
		set := external[i]
		if i != index && !copiesHigher(set, external[index], ranks) {
			continue
		}
		data, err := composeExternalRuleSetFile(set, external[:i], manual, payloads, ranks)
		if err != nil {
			return nil, err
		}
		_, path := BindingPath(directory, set)
		files = append(files, File{Path: path, Data: data, Mode: 0600})
	}
	return files, nil
}

// composeExternalRuleSetFile merges the ingested subscription entries with the
// concrete matches that outrank the set: manual rules of other outbounds that
// sort ahead of it, and the entries of higher-ranked subscribed lists. The first
// match wins at runtime, so without these carve-outs a broad list would swallow
// its own exceptions.
func composeExternalRuleSetFile(
	set RuleSet,
	higherRanked []RuleSet,
	manual []routingCandidate,
	payloads Sources,
	pinnedRank map[string]int,
) ([]byte, error) {
	var manualExclusions []Rule
	for _, candidate := range manual {
		if candidate.Disabled || candidate.Outbound == set.Outbound {
			continue
		}
		// Same-scope matches only need to rank ahead; an equal-priority domain or
		// process rule is the more specific statement of intent. IP matches only
		// exclude on a strictly higher priority: at equal priority the domain
		// scope already ranks ahead, and an equal-priority CIDR rule inverted
		// into a domain list would swallow fake-IP destinations wholesale.
		if !manualAhead(candidate.Rule, set) {
			continue
		}
		manualExclusions = append(manualExclusions, candidate.Rule)
	}
	exclusions := headlessMatches(manualExclusions)
	for _, other := range higherRanked {
		if !copiesHigher(set, other, pinnedRank) {
			continue
		}
		for _, rule := range payloads[other.ID] {
			exclusions = append(exclusions, rule)
		}
	}
	sourceRules := make([]any, 0, len(payloads[set.ID]))
	for _, rule := range payloads[set.ID] {
		sourceRules = append(sourceRules, rule)
	}
	sourceRules = excluding(sourceRules, exclusions)
	payload, err := json.Marshal(map[string]any{
		"version": RuleSetVersion,
		"rules":   sourceRules,
	})
	if err != nil {
		return nil, fmt.Errorf("编码外部规则集失败：%w", err)
	}
	return append(payload, '\n'), nil
}

func manualAhead(rule Rule, set RuleSet) bool {
	return set.ManualFirst || rule.Priority > set.Priority || (rule.Priority == set.Priority && rule.MatchType != MatchIP)
}

// sortedExternalRuleSets orders the live sets the way the plan references them:
// by descending priority, ties broken by name so the output stays stable.
func sortedExternalRuleSets(sets []RuleSet) []RuleSet {
	sorted := append([]RuleSet(nil), sets...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Priority != sorted[j].Priority {
			return sorted[i].Priority > sorted[j].Priority
		}
		return strings.ToLower(sorted[i].Name) < strings.ToLower(sorted[j].Name)
	})
	return sorted
}

func Outbounds(outbounds []string, rules []Rule, sets []RuleSet) []string {
	seen := make(map[string]struct{}, len(outbounds)+len(rules))
	result := make([]string, 0, len(outbounds)+len(rules))
	for _, outbound := range outbounds {
		outbound = strings.TrimSpace(outbound)
		if outbound == "" {
			continue
		}
		if _, exists := seen[outbound]; exists {
			continue
		}
		seen[outbound] = struct{}{}
		result = append(result, outbound)
	}
	// A rule can reference an adapter selected immediately before a save. Keep
	// its file ready even if an older active manifest did not list it; it will be
	// referenced after the normal engine restart that applies adapter changes.
	missing := []string{}
	for _, rule := range rules {
		if rule.Disabled {
			continue
		}
		if _, exists := seen[rule.Outbound]; exists {
			continue
		}
		seen[rule.Outbound] = struct{}{}
		missing = append(missing, rule.Outbound)
	}
	// A subscribed list is bound to one outbound as a whole, so it reserves a
	// file the same way an individual rule does.
	for _, set := range sets {
		if _, exists := seen[set.Outbound]; exists {
			continue
		}
		seen[set.Outbound] = struct{}{}
		missing = append(missing, set.Outbound)
	}
	sort.Strings(missing)
	return append(result, missing...)
}

func pinnedExit(outbound string) bool { return Remote(outbound) || ProxyID(outbound) != "" }

func buildSingBoxRuleSetBindings(directory string, outbounds []string) []singBoxRuleSetBinding {
	bindings := make([]singBoxRuleSetBinding, 0, len(outbounds)*4)
	for _, scope := range []string{ScopeProcess, ScopeDomain, ScopeIP, ruleSetScopeCustomIP} {
		for _, outbound := range outbounds {
			if pinnedExit(outbound) && scope == ruleSetScopeCustomIP {
				continue
			}
			bindings = append(bindings, newSingBoxRuleSetBinding(directory, scope, outbound))
		}
	}
	// These sets are only used inside the process-scoped compatibility rules.
	// Keep stable files for every adapter so later edits can be hot-reloaded.
	early := make([]singBoxRuleSetBinding, 0, len(outbounds))
	for _, outbound := range outbounds {
		if strings.HasPrefix(outbound, "nic_") {
			early = append(early, newSingBoxRuleSetBinding(directory, ruleSetScopeEarlyIP, outbound))
		}
	}
	return append(early, bindings...)
}

func newSingBoxRuleSetBinding(directory, scope, outbound string) singBoxRuleSetBinding {
	digest := sha256.Sum256([]byte(scope + "\x00" + outbound))
	suffix := hex.EncodeToString(digest[:8])
	return singBoxRuleSetBinding{
		Scope: scope, Outbound: outbound,
		Tag:  "hypomux-" + scope + "-" + suffix,
		Path: filepath.Join(directory, scope+"-"+suffix+".json"),
	}
}

// Compile derives both the pinned TUN references and all watchable files
// solely from the supplied facts. A non-nil manifest denotes a refresh of an
// existing instance. New references must wait for the next full plan.
func Compile(directory string, rules []Rule, live []RuleSet, payloads Sources, outbounds []string, usesFakeIP bool, pinned *Manifest) (Plan, []File, error) {
	return CompileWithRemotePlan(directory, rules, live, payloads, outbounds, usesFakeIP, pinned, "")
}

func CompileWithRemotePlan(directory string, rules []Rule, live []RuleSet, payloads Sources, outbounds []string, usesFakeIP bool, pinned *Manifest, digest string, proxies ...ProxyServer) (Plan, []File, error) {
	return CompileSession(directory, rules, live, payloads, outbounds, usesFakeIP, pinned, digest, proxies, "", nil, "")
}

// CompileSession translates only the runtime copy of manual rules.
// Slots are fixed SOCKS outbounds in the main configuration. Their
// destinations and opaque per-session password are never in the manifest.
func CompileSession(directory string, rules []Rule, live []RuleSet, payloads Sources, outbounds []string, usesFakeIP bool, pinned *Manifest, digest string, proxies []ProxyServer, session string, slots map[string]string, defaultProxy string) (Plan, []File, error) {
	proxyDigest := ProxyDigest(ProxyBindings(rules, defaultProxy), proxies)
	if pinned != nil && pinned.ProxySession != "" {
		session, slots = pinned.ProxySession, pinned.ProxySlots
	}
	if session != "" {
		rules = slices.Clone(rules)
		for i, r := range rules {
			if r.Disabled || ProxyID(r.Outbound) == "" {
				continue
			}
			tag := slots[r.Outbound]
			if ProxyID(tag) == "" || !slices.Contains(outbounds, tag) {
				return Plan{}, nil, fmt.Errorf("缺少代理会话出口")
			}
			rules[i].Outbound = tag
		}
	}
	outbounds = Outbounds(outbounds, rules, live)
	bindings := buildSingBoxRuleSetBindings(directory, outbounds)
	candidates := manualRoutingCandidates(rules)
	sortCandidates(candidates)
	overlaps := overlappingRules(candidates)
	external := sortedExternalRuleSets(live)
	plan := Plan{
		LiveProxies:        session != "",
		UsesFakeIP:         usesFakeIP,
		Definitions:        make([]any, 0, len(bindings)+len(live)),
		EarlyRouteRules:    make([]any, 0, len(outbounds)),
		UserRouteRules:     make([]any, 0, len(outbounds)*3),
		ExternalRouteRules: make([]any, 0, len(live)),
	}
	files := make([]File, 0, len(bindings)+len(live)+1)
	if session != "" {
		// When a match moves between proxies, sing-box may reload the
		// two watched files in either order. Keep the union of proxied
		// destinations in a separate guard, unchanged during that move.
		var proxied []Rule
		for _, r := range rules {
			if !r.Disabled && ProxyID(r.Outbound) != "" {
				proxied = append(proxied, r)
			}
		}
		matches := append([]any{}, headlessMatches(proxied)...)
		payload, err := json.Marshal(map[string]any{"version": RuleSetVersion, "rules": matches})
		if err != nil {
			return Plan{}, nil, err
		}
		plan.ProxyGuard = "hypomux-proxy-scope"
		path := filepath.Join(directory, "proxy-scope.json")
		files = append(files, File{Path: path, Data: append(payload, '\n'), Mode: 0600})
		plan.Definitions = append(plan.Definitions, map[string]any{
			"type": "local", "tag": plan.ProxyGuard, "format": "source", "path": path,
		})
		plan.PriorityRuleSets = append(plan.PriorityRuleSets, plan.ProxyGuard)
	}
	// A single authenticated listener can serve several types of rule.
	// Only materialize scopes that are bound to this pinned session.
	type group struct{ exit, scope string }
	var groups map[group][]Rule
	for _, r := range rules {
		if r.Disabled || !pinnedExit(r.Outbound) {
			continue
		}
		if normalized, err := normalizeRule(r); err != nil || normalized != r {
			return Plan{}, nil, fmt.Errorf("代理或网关分流规则未规范化或缺少目标")
		}
		if groups == nil {
			groups = make(map[group][]Rule)
			plan.PinnedScopes = make(map[string]map[string]any)
		}
		key := group{r.Outbound, r.MatchType}
		groups[key] = append(groups[key], r)
	}
	for _, binding := range bindings {
		if pinnedExit(binding.Outbound) && !(session != "" && ProxyID(binding.Outbound) != "") {
			groupRules := groups[group{binding.Outbound, binding.Scope}]
			if len(groupRules) == 0 {
				continue
			}
			matches := headlessMatches(groupRules)
			if len(matches) != 1 {
				return Plan{}, nil, fmt.Errorf("同一代理或网关出口不能绑定多个服务地址")
			}
			plan.PinnedScopes[binding.Tag] = matches[0].(map[string]any)
		}
		sourceRules := buildSingBoxSourceRules(candidates, overlaps, binding)
		payload, err := json.MarshalIndent(map[string]any{
			"version": RuleSetVersion,
			"rules":   sourceRules,
		}, "", "  ")
		if err != nil {
			return Plan{}, nil, fmt.Errorf("编码 sing-box 规则集失败：%w", err)
		}
		payload = append(payload, '\n')
		files = append(files, File{Path: binding.Path, Data: payload, Mode: 0o600})
		plan.Definitions = append(plan.Definitions, map[string]any{
			"type": "local", "tag": binding.Tag, "format": "source", "path": binding.Path,
		})
		reference := map[string]any{
			"rule_set": []string{binding.Tag}, "outbound": binding.Outbound,
		}
		if binding.Outbound == OutboundReject {
			delete(reference, "outbound")
			reference["action"] = "reject"
		}
		if binding.Scope == ruleSetScopeEarlyIP {
			plan.EarlyRouteRules = append(plan.EarlyRouteRules, reference)
		} else if binding.Scope == ruleSetScopeCustomIP {
			// Explicit IP priorities must also take precedence over proxy bypass.
			plan.PriorityRuleSets = append(plan.PriorityRuleSets, binding.Tag)
		} else {
			plan.UserRouteRules = append(plan.UserRouteRules, reference)
			if binding.Scope == ScopeProcess || binding.Scope == ScopeDomain || pinnedExit(binding.Outbound) {
				plan.PriorityRuleSets = append(plan.PriorityRuleSets, binding.Tag)
			}
		}
	}
	// The watched external files are recomposed from the ingested payloads, never
	// rewritten from the subscription itself, so manual-rule carve-outs stay in
	// sync with every routing edit without a refetch. A rule-set file cannot
	// reference another rule-set (sing-box rejects the recursion), which is why
	// the carve-outs are materialized as concrete headless rules and the
	// rule_set references live only in the pinned main configuration.
	order, ranks := externalRanks(external, pinned)
	for index, set := range external {
		tag, path := BindingPath(directory, set)
		payload, err := composeExternalRuleSetFile(set, external[:index], candidates, payloads, ranks)
		if err != nil {
			return Plan{}, nil, err
		}
		files = append(files, File{Path: path, Data: payload, Mode: 0o600})
		plan.Definitions = append(plan.Definitions, map[string]any{
			"type": "local", "tag": tag, "format": "source", "path": path,
		})
		reference := map[string]any{
			"rule_set": []any{tag}, "outbound": set.Outbound,
		}
		if set.Outbound == OutboundReject {
			delete(reference, "outbound")
			reference["action"] = "reject"
		}
		plan.ExternalRouteRules = append(plan.ExternalRouteRules, reference)
		// Subscribed lists carry user intent the same way manual rules do, so the
		// compatibility bypass must yield to them as well.
		plan.PriorityRuleSets = append(plan.PriorityRuleSets, tag)
	}
	if pinned == nil {
		manifest, err := json.MarshalIndent(Manifest{
			Version: ManifestVersion, Outbounds: outbounds, UsesFakeIP: usesFakeIP, PlanDigest: digest,
			CustomPriority: true, ExternalSets: Declarations(external), ExternalOrder: order,
			RemoteRules: remoteRules(rules), RuleDNS: ruleDNSRules(rules), ProxyDigest: proxyDigest, ProxySession: session, ProxySlots: slots, DefaultProxy: defaultProxy,
		}, "", "  ")
		if err != nil {
			return Plan{}, nil, fmt.Errorf("编码 sing-box 规则集清单失败：%w", err)
		}
		manifest = append(manifest, '\n')
		files = append(files, File{
			Path: filepath.Join(directory, ManifestName), Data: manifest, Mode: 0o600,
		})
	} else {
		// A disabled/deleted set still has a pinned route reference. Empty its
		// watched file so stale matches cannot steal traffic from remaining sets.
		active := make(map[string]bool, len(external))
		for _, set := range external {
			tag, _ := BindingPath(directory, set)
			active[tag] = true
		}
		for _, record := range pinned.ExternalSets {
			if active[record.Tag] {
				continue
			}
			if path := RetiredPath(directory, record.Tag); path != "" {
				files = append(files, File{Path: path, Data: EmptyPayload(), Mode: 0600})
			}
		}
	}
	return plan, files, nil
}

func RetiredPath(directory, tag string) string {
	suffix, ok := strings.CutPrefix(tag, "hypomux-ext-")
	if !ok || len(suffix) != 16 || strings.Trim(suffix, "0123456789abcdef") != "" {
		return ""
	}
	return filepath.Join(directory, "ext-"+suffix+".json")
}

func EmptyPayload() []byte {
	payload, _ := json.Marshal(map[string]any{"version": RuleSetVersion, "rules": []any{}})
	return payload
}

// NeedsFakeIP uses only subscriptions whose local sources were actually
// loaded. Never make a DNS decision from a separate filesystem probe.
func NeedsFakeIP(policy string, rules []Rule, live []RuleSet) bool {
	if policy != "off" && policy != "system" || len(live) > 0 {
		return true
	}
	for _, rule := range rules {
		if !rule.Disabled && (rule.MatchType == MatchDomain || rule.DNSServer != "") {
			return true
		}
	}
	return false
}

func remoteRules(rules []Rule) []Rule {
	var result []Rule
	for _, r := range rules {
		if !r.Disabled && Remote(r.Outbound) {
			result = append(result, r)
		}
	}
	return result
}

// ruleDNSRules records the active rules that pin a resolver or query type.
// Per-rule DNS behavior lives in the pinned main configuration, so changing it
// requires a TUN restart rather than a watched-file hot reload.
func ruleDNSRules(rules []Rule) []Rule {
	var result []Rule
	for _, r := range rules {
		if r.Disabled || r.MatchType == MatchIP {
			continue
		}
		server, err := NormalizeDNSServer(r.DNSServer)
		if err != nil {
			continue
		}
		queryType, err := NormalizeDNSQueryType(r.DNSQueryType)
		if err != nil {
			continue
		}
		if server == "" && (queryType == "" || queryType == "both") {
			continue
		}
		r.DNSServer = server
		r.DNSQueryType = queryType
		// Outbound changes hot-reload through rule-set files; only the
		// resolver binding and its ordering belong in the pinned manifest.
		r.Outbound = ""
		r.RemoteTarget = ""
		result = append(result, r)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].MatchType != result[j].MatchType {
			return result[i].MatchType < result[j].MatchType
		}
		if result[i].Value != result[j].Value {
			return result[i].Value < result[j].Value
		}
		return result[i].DNSServer < result[j].DNSServer
	})
	return result
}

// Remote listeners, destinations and credentials are immutable for the
// lifetime of the running TUN. Do not publish half of a route transition.
func RemoteChanged(rules []Rule, manifest Manifest) bool {
	return !slices.Equal(remoteRules(rules), manifest.RemoteRules)
}

// A retired reference can remain in the pinned file with an empty payload.
func supportsDeclarations(pinned, desired []Declaration) bool {
	for _, d := range desired {
		if !slices.ContainsFunc(pinned, func(p Declaration) bool { return p.Tag == d.Tag && p.Outbound == d.Outbound }) {
			return false
		}
	}
	return true
}

// RestartRequirement reports whether the currently declared references can
// express this policy. It is independent of the file publisher and OS.
// RuleDNSChanged reports whether active per-rule DNS overrides differ from the
// pinned manifest.
func RuleDNSChanged(rules []Rule, manifest Manifest) bool {
	return !slices.Equal(ruleDNSRules(rules), manifest.RuleDNS)
}

func RestartRequirement(rules []Rule, live []RuleSet, manifest Manifest, proxies ...ProxyServer) (bool, string) {
	if manifest.ProxyDigest != ProxyDigest(ProxyBindings(rules, manifest.DefaultProxy), proxies) {
		return true, "proxy_changed"
	}
	if RuleDNSChanged(rules, manifest) {
		return true, "dns_server_changed"
	}
	if RemoteChanged(rules, manifest) {
		return true, "remote_exit"
	}
	// An older manifest carries no declaration list, so any enabled list is a
	// change we cannot prove is already in the running configuration. Priority
	// edits alone stay hot — they only reorder content-level carve-outs — while
	// membership and outbound bindings change the pinned route rules.
	if !supportsDeclarations(manifest.ExternalSets, Declarations(live)) {
		return true, "external_ruleset_changed"
	}
	available := make(map[string]struct{}, len(manifest.Outbounds))
	for _, outbound := range manifest.Outbounds {
		available[outbound] = struct{}{}
	}
	for _, rule := range rules {
		if rule.Disabled {
			continue
		}
		if rule.Priority > 0 && !manifest.CustomPriority {
			return true, "priority_changed"
		}
		outbound := rule.Outbound
		if manifest.ProxySession != "" && ProxyID(outbound) != "" {
			outbound = manifest.ProxySlots[outbound]
		}
		if _, ok := available[outbound]; !ok {
			return true, "outbound_changed"
		}
	}
	if !manifest.UsesFakeIP && NeedsFakeIP("off", rules, live) {
		return true, "enable_fakeip"
	}
	return false, ""
}
