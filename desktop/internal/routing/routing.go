package routing

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"golang.org/x/net/idna"
)

const (
	MatchProcess   = "process"
	MatchDomain    = "domain"
	MatchIP        = "ip"
	OutboundReject = "reject"

	RoutingBatchMaxValues = 2000

	RoutingBatchAdd       = "add"
	RoutingBatchDuplicate = "duplicate"
	RoutingBatchConflict  = "conflict"
	RoutingBatchInvalid   = "invalid"

	RoutingBackupFormat  = "hypomux-routing-rules"
	RoutingBackupVersion = 3
)

type Rule struct {
	Disabled  bool   `json:"disabled,omitempty"`
	Priority  int    `json:"priority,omitempty"`
	MatchType string `json:"match_type"`
	Value     string `json:"value"`
	Outbound  string `json:"outbound"`
	// Persist the endpoint the user selected. A pairing plan may be replaced
	// outside the application and an exit ID alone does not pin a service.
	RemoteTarget string `json:"remote_target,omitempty"`
	// DNSServer optionally overrides the resolver used for domains matched by
	// this rule. It applies to domain and process rules in TUN mode.
	DNSServer string `json:"dns_server,omitempty"`
	// DNSQueryType optionally selects A, AAAA or both for domain resolution.
	DNSQueryType string `json:"dns_query_type,omitempty"`
}

func (r *Rule) UnmarshalJSON(data []byte) error {
	rules, err := expandRoutingRule(data)
	if err != nil {
		return err
	}
	if len(rules) != 1 {
		return fmt.Errorf("一条 JSON 规则包含 %d 个匹配值；请通过旧版规则迁移器展开", len(rules))
	}
	*r = rules[0]
	return nil
}

func expandRoutingRule(data []byte) ([]Rule, error) {
	raw, err := jsonobject.FoldedFields(data)
	if err != nil {
		return nil, err
	}
	var disabled bool
	var priority int
	if payload := raw["disabled"]; payload != nil {
		if err := json.Unmarshal(payload, &disabled); err != nil || string(payload) == "null" {
			return nil, fmt.Errorf("规则 disabled 必须是布尔值")
		}
	}
	if payload := raw["priority"]; payload != nil {
		if err := json.Unmarshal(payload, &priority); err != nil || string(payload) == "null" {
			return nil, fmt.Errorf("规则 priority 必须是整数")
		}
	}
	var matchType, outbound, remoteTarget, dnsServer, dnsQueryType string
	if payload := raw["remote_target"]; payload != nil && (json.Unmarshal(payload, &remoteTarget) != nil || remoteTarget == "") {
		return nil, fmt.Errorf("多路径目标必须是固定 IPv4 地址和端口或已授权的公网出口")
	}
	if payload := raw["dns_server"]; payload != nil && (json.Unmarshal(payload, &dnsServer) != nil || string(payload) == "null") {
		return nil, fmt.Errorf("规则 dns_server 必须是字符串")
	}
	if payload := raw["dns_query_type"]; payload != nil && (json.Unmarshal(payload, &dnsQueryType) != nil || string(payload) == "null") {
		return nil, fmt.Errorf("规则 dns_query_type 必须是字符串")
	}
	if payload := raw["match_type"]; payload != nil && (json.Unmarshal(payload, &matchType) != nil || string(payload) == "null") {
		return nil, fmt.Errorf("规则 match_type 必须是字符串")
	}
	if payload := raw["outbound"]; payload != nil && (json.Unmarshal(payload, &outbound) != nil || string(payload) == "null") {
		return nil, fmt.Errorf("规则 outbound 必须是字符串")
	}
	// V1 can name the type alongside a legacy list. Never silently discard
	// a second match expression when the modern value is also present.
	matchType = canonicalMatchType(matchType)
	var legacy []string
	if raw["process_name"] != nil {
		legacy = append(legacy, MatchProcess)
	}
	if raw["domain"] != nil || raw["domain_suffix"] != nil {
		legacy = append(legacy, MatchDomain)
	}
	if raw["ip_cidr"] != nil || raw["ip"] != nil {
		legacy = append(legacy, MatchIP)
	}
	if len(legacy) > 0 {
		if len(legacy) != 1 || raw["value"] != nil || (matchType != "" && matchType != legacy[0]) {
			return nil, fmt.Errorf("规则包含相互冲突的匹配字段")
		}
		matchType = legacy[0]
	} else if matchType == "" {
		return nil, fmt.Errorf("规则缺少匹配类型")
	}
	values := []string{}
	if payload := raw["value"]; payload != nil {
		var value string
		if err := json.Unmarshal(payload, &value); err != nil {
			return nil, fmt.Errorf("规则 value 必须是字符串")
		}
		values = append(values, value)
	} else {
		fields := map[string][]string{
			MatchProcess: {"process_name"},
			MatchDomain:  {"domain", "domain_suffix"},
			MatchIP:      {"ip_cidr", "ip"},
		}[matchType]
		for _, field := range fields {
			payload := raw[field]
			if payload == nil {
				continue
			}
			var many []string
			if err := json.Unmarshal(payload, &many); err == nil {
				values = append(values, many...)
				continue
			}
			var one string
			if err := json.Unmarshal(payload, &one); err != nil {
				return nil, fmt.Errorf("规则字段 %s 必须是字符串或字符串数组", field)
			}
			values = append(values, one)
		}
	}
	if len(values) == 0 {
		return nil, fmt.Errorf("规则没有匹配值")
	}
	rules := make([]Rule, 0, len(values))
	for _, value := range values {
		rules = append(rules, Rule{
			Disabled: disabled, Priority: priority,
			MatchType:    matchType,
			Value:        value,
			Outbound:     strings.TrimSpace(outbound),
			RemoteTarget: remoteTarget,
			DNSServer:    dnsServer,
			DNSQueryType: dnsQueryType,
		})
	}
	return rules, nil
}

type Validation struct {
	Valid     bool   `json:"valid"`
	Rule      Rule   `json:"rule"`
	Message   string `json:"message,omitempty"`
	Duplicate bool   `json:"duplicate"`
}

type BatchItem struct {
	Input            string `json:"input"`
	Status           string `json:"status"`
	Rule             Rule   `json:"rule"`
	Message          string `json:"message,omitempty"`
	ExistingOutbound string `json:"existing_outbound,omitempty"`
}

type BatchPreview struct {
	Items          []BatchItem `json:"items"`
	AddCount       int         `json:"add_count"`
	DuplicateCount int         `json:"duplicate_count"`
	ConflictCount  int         `json:"conflict_count"`
	InvalidCount   int         `json:"invalid_count"`
}

type Snapshot struct {
	// Published is a receipt for a write to the declared watch files. It does not imply that the runtime has reloaded them.
	Published       bool        `json:"published,omitempty"`
	Revision        string      `json:"revision"`
	MatchOrder      []string    `json:"match_order"`
	Rules           []Rule      `json:"rules"`
	Proxies         []ProxyView `json:"proxies"`
	Outbounds       []Outbound  `json:"outbounds"`
	RestartRequired bool        `json:"restart_required"`
	RestartReason   string      `json:"restart_reason,omitempty"`
}

type Outbound struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Target string `json:"target,omitempty"`
}

var remoteID = regexp.MustCompile(`^remote_[a-z0-9_]{1,41}$`)

// Dynamic grants are explicit. A rule can never migrate between the
// IPv4-only and dual-stack grants without a new user selection.
const PublicTarget = "public"
const DualTarget = "dual"

func DynamicTarget(target string) bool { return target == PublicTarget || target == DualTarget }

func Remote(id string) bool { return remoteID.MatchString(id) }

func Validate(rule Rule, existing []Rule, inventory []adapters.View, targets ...map[string]string) Validation {
	normalized, err := normalizeRule(rule)
	if err != nil {
		return Validation{Valid: false, Rule: rule, Message: err.Error()}
	}
	if err := ValidateOutbounds([]Rule{normalized}, inventory, targets...); err != nil {
		return Validation{Valid: false, Rule: normalized, Message: err.Error()}
	}
	identity := ruleIdentity(normalized)
	for _, candidate := range existing {
		value, candidateErr := normalizeRule(candidate)
		if candidateErr == nil && ruleIdentity(value) == identity {
			return Validation{
				Valid: false, Rule: normalized, Duplicate: true,
				Message: "相同类型和匹配值的规则已存在",
			}
		}
	}
	return Validation{Valid: true, Rule: normalized}
}

func PreviewBatch(
	inventory []adapters.View,
	matchType string,
	values []string,
	outbound string,
	existing []Rule,
	defaultOutbound string,
	proxies []ProxyServer,
) (BatchPreview, error) {
	if len(values) == 0 {
		return BatchPreview{}, fmt.Errorf("批量输入不能为空")
	}
	if len(values) > RoutingBatchMaxValues {
		return BatchPreview{}, fmt.Errorf("单次最多预检 %d 条规则", RoutingBatchMaxValues)
	}
	outbound = strings.TrimSpace(outbound)
	if !ValidOutbound(outbound) && ProxyID(outbound) == "" {
		return BatchPreview{}, fmt.Errorf("未知出口通道")
	}
	if err := ValidateOutbounds([]Rule{{Outbound: outbound}}, inventory); err != nil {
		return BatchPreview{}, err
	}

	rulesByIdentity := make(map[string]Rule, len(existing))
	for _, raw := range existing {
		rule, err := normalizeRule(raw)
		if err == nil {
			rulesByIdentity[ruleIdentity(rule)] = rule
		}
	}
	preview := BatchPreview{Items: make([]BatchItem, 0, len(values))}
	seenBatch := make(map[string]struct{}, len(values))
	for _, input := range values {
		rule, err := normalizeRule(Rule{
			MatchType: matchType,
			Value:     input,
			Outbound:  outbound,
		})
		item := BatchItem{Input: input, Rule: rule}
		if err != nil {
			item.Status = RoutingBatchInvalid
			item.Message = err.Error()
			preview.InvalidCount++
			preview.Items = append(preview.Items, item)
			continue
		}
		identity := ruleIdentity(rule)
		if _, duplicate := seenBatch[identity]; duplicate {
			item.Status = RoutingBatchDuplicate
			item.Message = "批量输入中存在重复项"
			preview.DuplicateCount++
			preview.Items = append(preview.Items, item)
			continue
		}
		seenBatch[identity] = struct{}{}
		if current, exists := rulesByIdentity[identity]; exists {
			// Replacing an outbound must not change whether the rule is enabled
			// or its saved priority.
			item.Rule.Disabled = current.Disabled
			item.Rule.Priority = current.Priority
			item.Rule.DNSServer = current.DNSServer
			item.Rule.DNSQueryType = current.DNSQueryType
			item.ExistingOutbound = current.Outbound
			if current.Outbound == rule.Outbound {
				item.Status = RoutingBatchDuplicate
				item.Message = "当前规则中已存在"
				preview.DuplicateCount++
			} else {
				item.Status = RoutingBatchConflict
				item.Message = "当前规则已指向其他出口"
				preview.ConflictCount++
			}
			preview.Items = append(preview.Items, item)
			continue
		}
		item.Status = RoutingBatchAdd
		rulesByIdentity[identity] = rule
		preview.AddCount++
		preview.Items = append(preview.Items, item)
	}
	if preview.InvalidCount == 0 && (ProxyID(outbound) != "" || ProxyID(defaultOutbound) != "" || HasProxy(existing)) {
		// A batch may skip conflicts or replace all of them. Keep the
		// preview available if either choice produces a valid edit.
		check := func() error {
			rules := slices.Collect(maps.Values(rulesByIdentity))
			return ValidateProxies(ProxyBindings(rules, defaultOutbound), proxies)
		}
		if preview.AddCount > 0 {
			if err := check(); err == nil || preview.ConflictCount == 0 {
				return preview, err
			}
		}
		if preview.ConflictCount > 0 {
			for _, item := range preview.Items {
				if item.Status == RoutingBatchConflict {
					rulesByIdentity[ruleIdentity(item.Rule)] = item.Rule
				}
			}
			return preview, check()
		}
	}
	return preview, nil
}

// Type order is stored even with no rules. Numeric priorities remain an internal
// encoding for stable, hot-reloadable rule-set files and legacy backup readers.
func MatchOrder(rules []Rule, order []string) []string {
	if ValidMatchOrder(order) {
		return append([]string(nil), order...)
	}
	order = []string{MatchProcess, MatchDomain, MatchIP}
	priority := map[string]int{}
	for _, rule := range rules {
		if rule.Priority > priority[rule.MatchType] {
			priority[rule.MatchType] = rule.Priority
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return priority[order[i]] > priority[order[j]] })
	return order
}

func ValidMatchOrder(order []string) bool {
	seen := map[string]bool{}
	for _, kind := range order {
		if (kind != MatchProcess && kind != MatchDomain && kind != MatchIP) || seen[kind] {
			return false
		}
		seen[kind] = true
	}
	return len(order) == 3
}

func WithMatchOrder(rules []Rule, order []string) []Rule {
	result := append([]Rule(nil), rules...)
	for i := range result {
		for rank, kind := range order {
			if canonicalMatchType(result[i].MatchType) == kind {
				result[i].Priority = 2 - rank
			}
		}
	}
	return result
}

func NormalizeStrict(rules []Rule) ([]Rule, error) {
	result := make([]Rule, 0, len(rules))
	seen := make(map[string]int, len(rules))
	for index, raw := range rules {
		rule, err := normalizeRule(raw)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条规则无效：%w", index+1, err)
		}
		identity := ruleIdentity(rule)
		if previous, duplicate := seen[identity]; duplicate {
			first := result[previous]
			if first.Outbound != rule.Outbound || first.Priority != rule.Priority || first.Disabled != rule.Disabled || first.RemoteTarget != rule.RemoteTarget || first.DNSServer != rule.DNSServer || first.DNSQueryType != rule.DNSQueryType {
				return nil, fmt.Errorf("第 %d 条规则与已有的 %s 匹配项 %q 冲突", index+1, rule.MatchType, rule.Value)
			}
			continue
		}
		seen[identity] = len(result)
		result = append(result, rule)
	}
	sortRules(result)
	return result, nil
}

func (rule Rule) matchesService(target string) bool {
	if DynamicTarget(target) {
		if rule.RemoteTarget != target {
			return false
		}
		switch rule.MatchType {
		case MatchIP:
			prefix, err := netip.ParsePrefix(rule.Value)
			return err == nil && (prefix.Addr().Is4() || target == DualTarget && !prefix.Addr().Is4In6()) && prefix.Masked().String() == rule.Value
		case MatchProcess, MatchDomain:
			return rule.Value != ""
		}
		return false
	}
	dst, err := netip.ParseAddrPort(target)
	if err != nil || !dst.Addr().Is4() || dst.String() != target ||
		(dst.Port() != 80 && dst.Port() != 443 && dst.Port() < 1024) {
		return false
	}
	switch rule.MatchType {
	case MatchIP:
		// The first IP-only profiles did not contain a saved port.
		return rule.Value == dst.Addr().String()+"/32" && (rule.RemoteTarget == "" || rule.RemoteTarget == target)
	case MatchProcess, MatchDomain:
		return rule.Value != "" && rule.RemoteTarget == target
	}
	return false
}

func ValidateOutbounds(rules []Rule, adapters []adapters.View, targets ...map[string]string) error {
	available := AvailableOutbounds(adapters)
	for index, rule := range rules {
		if rule.Disabled {
			continue
		}
		if Remote(rule.Outbound) {
			if len(targets) == 1 && rule.matchesService(targets[0][rule.Outbound]) {
				continue
			}
			return fmt.Errorf("第 %d 条多路径规则的出口不可用或目标已变更，请检查网卡授权并重新选择配对目标", index+1)
		}
		if _, ok := available[BaseOutbound(rule.Outbound)]; !ok {
			return fmt.Errorf("第 %d 条分流规则引用了未启用或不可用的网卡出口：%s", index+1, rule.Outbound)
		}
	}
	return nil
}

func normalizeRule(rule Rule) (Rule, error) {
	if rule.Priority < 0 || rule.Priority > 999 {
		return Rule{}, fmt.Errorf("优先级必须是 0–999 的整数")
	}
	rule.MatchType = canonicalMatchType(rule.MatchType)
	rule.Outbound = strings.TrimSpace(rule.Outbound)
	if rule.MatchType != MatchProcess && rule.MatchType != MatchDomain && rule.MatchType != MatchIP {
		return Rule{}, fmt.Errorf("未知匹配类型")
	}
	if !ValidOutbound(rule.Outbound) && !Remote(rule.Outbound) && ProxyID(rule.Outbound) == "" {
		return Rule{}, fmt.Errorf("未知出口通道")
	}
	value := strings.TrimSpace(rule.Value)
	switch rule.MatchType {
	case MatchProcess:
		if value == "" || len(value) > 260 || strings.ContainsAny(value, "/\\:\x00") {
			return Rule{}, fmt.Errorf("进程名不能为空，且不能包含路径或冒号")
		}
	case MatchDomain:
		value = strings.ToLower(strings.TrimSuffix(value, "."))
		if strings.Contains(value, "*") {
			normalized, err := normalizeDomainPattern(value)
			if err != nil {
				return Rule{}, err
			}
			value = normalized
			break
		}
		value = strings.TrimPrefix(value, ".")
		if value == "" || len(value) > 253 || strings.ContainsAny(value, "/\\:\x00?#@ ") || isAddress(value) {
			return Rule{}, fmt.Errorf("请输入有效域名，不要包含协议、端口或路径")
		}
		ascii, err := idna.Lookup.ToASCII(value)
		if err != nil || len(ascii) > 253 {
			return Rule{}, fmt.Errorf("域名格式无效")
		}
		for _, label := range strings.Split(ascii, ".") {
			if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
				return Rule{}, fmt.Errorf("域名标签格式无效")
			}
		}
		value = strings.ToLower(ascii)
	case MatchIP:
		if value == "" || len(value) > 64 {
			return Rule{}, fmt.Errorf("请输入有效 IP 或 CIDR")
		}
		if !strings.Contains(value, "/") {
			addr, err := netip.ParseAddr(value)
			if err != nil || addr.Zone() != "" {
				return Rule{}, fmt.Errorf("请输入有效 IP 或 CIDR")
			}
			addr = addr.Unmap()
			value = netip.PrefixFrom(addr, addr.BitLen()).String()
		} else {
			prefix, err := netip.ParsePrefix(value)
			if err != nil {
				return Rule{}, fmt.Errorf("请输入有效 IP 或 CIDR")
			}
			if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
				prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
			}
			value = prefix.Masked().String()
		}
	}
	rule.Value = value
	if server, err := NormalizeDNSServer(rule.DNSServer); err != nil {
		return Rule{}, err
	} else if server != "" && rule.MatchType == MatchIP {
		return Rule{}, fmt.Errorf("IP 规则不支持指定 DNS 服务器")
	} else {
		rule.DNSServer = server
	}
	queryType, err := NormalizeDNSQueryType(rule.DNSQueryType)
	if err != nil {
		return Rule{}, err
	}
	if queryType != "" && rule.MatchType == MatchIP {
		return Rule{}, fmt.Errorf("IP 规则不支持指定 DNS 查询类型")
	}
	rule.DNSQueryType = queryType
	if rule.RemoteTarget != "" {
		if !Remote(rule.Outbound) || !rule.matchesService(rule.RemoteTarget) {
			return Rule{}, fmt.Errorf("多路径目标与出口不符或地址、端口无效")
		}
	} else if Remote(rule.Outbound) && rule.MatchType == MatchIP {
		p, err := netip.ParsePrefix(value)
		if err != nil || !p.Addr().Is4() || p.Bits() != 32 {
			return Rule{}, fmt.Errorf("多路径出口只能匹配单个 IPv4 地址")
		}
	} else if Remote(rule.Outbound) {
		return Rule{}, fmt.Errorf("多路径进程与域名规则须绑定配对目标")
	}
	return rule, nil
}

func canonicalMatchType(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "process", "process_name":
		return MatchProcess
	case "domain", "domain_suffix":
		return MatchDomain
	case "ip", "ip_cidr":
		return MatchIP
	default:
		return strings.ToLower(strings.TrimSpace(value))
	}
}

func ValidOutbound(value string) bool {
	if value == "aggregation" || value == "direct" || value == OutboundReject {
		return true
	}
	id, ok := strings.CutPrefix(value, "nic_")
	return ok && len(value) <= 260 && id != "" && id == strings.TrimSpace(id) && !strings.ContainsAny(id, "\x00\r\n\t")
}

func ruleIdentity(rule Rule) string {
	return rule.MatchType + "\x00" + strings.ToLower(rule.Value)
}

func sortRules(rules []Rule) {
	candidates := manualRoutingCandidates(rules)
	sortCandidates(candidates)
	for index, candidate := range candidates {
		rules[index] = candidate.Rule
	}
}

func isAddress(value string) bool {
	addr, err := netip.ParseAddr(value)
	return err == nil && addr.Zone() == ""
}
