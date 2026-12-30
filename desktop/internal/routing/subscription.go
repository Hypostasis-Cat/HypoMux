package routing

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// entryKinds is the closed set of match kinds a subscription may
// contribute. Everything else a provider ships is counted as ignored rather
// than silently rerouted.
var entryKinds = []string{
	"domain", "domain_suffix", "domain_keyword", "domain_regex", "ip_cidr",
}

// SourceRule contains only validated alternatives for supported match fields.
type SourceRule map[string][]string

// Sources contains the verified contents of each subscription by ID.
type Sources map[string][]SourceRule

type Subscription struct {
	Rules   []SourceRule
	Entries int
	Ignored int
	Format  string
}

// MaxSubscriptionBytes applies before decoding either provider format.
const MaxSubscriptionBytes = 16 << 20

// ParseSubscription accepts the two provider formats the ecosystem
// publishes: a sing-box source rule-set (JSON, detected by its leading brace)
// and a Clash rule provider (YAML payload list). Format detection runs on the
// payload itself so a mislabelled Content-Type cannot break ingestion.
func ParseSubscription(body []byte) (Subscription, error) {
	if len(body) > MaxSubscriptionBytes {
		return Subscription{}, errors.New("订阅内容超过 16 MiB")
	}
	if !utf8.Valid(body) {
		return Subscription{}, errors.New("订阅内容不是有效的 UTF-8 文本")
	}
	body = bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf")))
	if len(body) > 0 && body[0] == '{' {
		return parseSingBoxSourceSubscription(body)
	}
	return parseClashProviderSubscription(body)
}

func parseSingBoxSourceSubscription(body []byte) (Subscription, error) {
	var document struct {
		Version int              `json:"version"`
		Rules   []map[string]any `json:"rules"`
	}
	if err := json.Unmarshal(body, &document); err != nil {
		return Subscription{}, fmt.Errorf("订阅内容不是有效的 sing-box 源格式：%w", err)
	}
	if document.Version < 1 || document.Version > RuleSetVersion {
		return Subscription{}, fmt.Errorf("订阅内容的 sing-box 源版本 %d 不受支持", document.Version)
	}
	result := Subscription{Format: RuleSetFormatSingBoxSource, Rules: []SourceRule{}}
	for _, rule := range document.Rules {
		entry, values, ok := externalEntryFromRule(rule)
		if ok {
			result.Rules = append(result.Rules, entry)
			result.Entries += values
		} else {
			result.Ignored++
		}
	}
	if result.Entries == 0 {
		return Subscription{}, errors.New("订阅内容没有可用的域名或 IP 条目")
	}
	return result, nil
}

// externalEntryFromRule keeps a rule only when every field is a match kind the
// plan compiler can emit verbatim. Logical or exotic rules would either change
// the list's meaning or reference another rule-set, which sing-box rejects
// inside rule-set files.
func externalEntryFromRule(rule map[string]any) (SourceRule, int, bool) {
	for key := range rule {
		if !slices.Contains(entryKinds, key) {
			return nil, 0, false
		}
	}
	entry := SourceRule{}
	values := 0
	for _, kind := range entryKinds {
		raw, exists := rule[kind]
		if !exists {
			continue
		}
		list, ok := raw.([]any)
		if scalar, scalarOK := raw.(string); scalarOK {
			list, ok = []any{scalar}, true
		}
		if !ok {
			return nil, 0, false
		}
		cleaned := make([]string, 0, len(list))
		for _, item := range list {
			value, ok := item.(string)
			if !ok || strings.TrimSpace(value) == "" {
				return nil, 0, false
			}
			if kind == "domain_regex" {
				if _, err := regexp.Compile(value); err != nil {
					return nil, 0, false
				}
			}
			cleaned = append(cleaned, strings.TrimSpace(value))
		}
		if len(cleaned) == 0 {
			// An empty array contributes nothing; the kind is simply omitted
			// rather than asserted on later.
			continue
		}
		entry[kind] = cleaned
		values += len(cleaned)
	}
	if len(entry) == 0 {
		return nil, 0, false
	}
	if !validIPCIDRValues(entry["ip_cidr"]) {
		return nil, 0, false
	}
	return entry, values, true
}

func validIPCIDRValues(values []string) bool {
	for _, value := range values {
		if !isAddress(value) {
			if _, err := netip.ParsePrefix(value); err != nil {
				return false
			}
		}
	}
	return true
}

// Inspect the YAML tree directly. Decoding aliases into a Go slice would expand
// arbitrary provider data. Never interpret siblings or another document as rules.
func parseClashProviderSubscription(body []byte) (Subscription, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(body))
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return Subscription{}, errors.New("订阅内容不是有效的 Clash YAML")
	}
	if err := decoder.Decode(&yaml.Node{}); err != io.EOF {
		return Subscription{}, errors.New("订阅只能包含一个 YAML 文档")
	}
	root := doc.Content[0]
	var payload *yaml.Node
	for i := 0; i < len(root.Content); i += 2 {
		key := root.Content[i]
		if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" {
			return Subscription{}, errors.New("订阅包含无效的顶层字段")
		}
		if key.Value != "payload" {
			continue
		}
		if payload != nil {
			return Subscription{}, errors.New("订阅包含重复的 payload")
		}
		payload = root.Content[i+1]
	}
	if payload == nil || payload.Kind != yaml.SequenceNode || payload.ShortTag() != "!!seq" {
		return Subscription{}, errors.New("订阅内容缺少有效的 payload 列表")
	}
	result := Subscription{Format: RuleSetFormatClashProvider}
	// Accumulate by kind instead of allocating a retained map per domain.
	merged := SourceRule{}
	for _, node := range payload.Content {
		if node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
			return Subscription{}, fmt.Errorf("payload 第 %d 行必须是规则文本", node.Line)
		}
		item := strings.TrimSpace(node.Value)
		if item == "" {
			continue
		}
		entry, ok := externalEntryFromClashItem(item)
		if !ok {
			result.Ignored++
			continue
		}
		for k, values := range entry {
			merged[k] = append(merged[k], values...)
		}
		result.Entries++
	}
	if result.Entries == 0 {
		return Subscription{}, errors.New("订阅 payload 中没有可用的域名或 IP 条目")
	}
	result.Rules = []SourceRule{merged}
	return result, nil
}

func externalEntryFromClashItem(item string) (SourceRule, bool) {
	if addr, err := netip.ParseAddr(item); err == nil && addr.Zone() == "" {
		return singleKindEntry("ip_cidr", netip.PrefixFrom(addr, addr.BitLen()).String())
	}
	if prefix, err := netip.ParsePrefix(item); err == nil {
		return singleKindEntry("ip_cidr", prefix.Masked().String())
	}
	upper := strings.ToUpper(item)
	switch {
	case strings.HasPrefix(upper, "DOMAIN-SUFFIX,"):
		return singleKindEntry("domain_suffix", normalizeRuleSetDomain(item[len("DOMAIN-SUFFIX,"):]))
	case strings.HasPrefix(upper, "DOMAIN,"):
		return singleKindEntry("domain", normalizeRuleSetDomain(item[len("DOMAIN,"):]))
	case strings.HasPrefix(upper, "DOMAIN-KEYWORD,"):
		value := strings.ToLower(strings.TrimSpace(item[len("DOMAIN-KEYWORD,"):]))
		if strings.ContainsAny(value, ", \r\n\t") {
			return nil, false
		}
		return singleKindEntry("domain_keyword", value)
	case strings.HasPrefix(upper, "DOMAIN-REGEX,"):
		return singleKindEntry("domain_regex", strings.TrimSpace(item[len("DOMAIN-REGEX,"):]))
	case strings.HasPrefix(upper, "IP-CIDR6,"), strings.HasPrefix(upper, "IP-CIDR,"):
		value, option, hasOption := strings.Cut(item[strings.Index(item, ",")+1:], ",")
		if hasOption && !strings.EqualFold(strings.TrimSpace(option), "no-resolve") {
			return nil, false
		}
		prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
		if err != nil {
			return nil, false
		}
		return singleKindEntry("ip_cidr", prefix.Masked().String())
	case strings.HasPrefix(item, "+."):
		// Clash's `+.example.com` matches the domain and every subdomain.
		domain := normalizeRuleSetDomain(item[2:])
		if domain == "" {
			return nil, false
		}
		return SourceRule{"domain": []string{domain}, "domain_suffix": []string{"." + domain}}, true
	case strings.HasPrefix(item, "*."), strings.HasPrefix(item, "."):
		dotted := item
		if strings.HasPrefix(item, "*.") {
			dotted = item[1:]
		}
		return singleKindEntry("domain_suffix", suffixValue(dotted))
	}
	if strings.ContainsAny(item, ",/") || strings.Contains(item, " ") {
		return nil, false
	}
	return singleKindEntry("domain", normalizeRuleSetDomain(item))
}

func singleKindEntry(kind, value string) (SourceRule, bool) {
	if value == "" {
		return nil, false
	}
	if kind == "domain_regex" {
		if _, err := regexp.Compile(value); err != nil {
			return nil, false
		}
	}
	return SourceRule{kind: []string{value}}, true
}

func normalizeRuleSetDomain(value string) string {
	value = strings.TrimSpace(value)
	if strings.ContainsAny(value, "*,") {
		return ""
	}
	rule, err := normalizeRule(Rule{MatchType: MatchDomain, Value: value, Outbound: "direct"})
	if err != nil {
		return ""
	}
	return rule.Value
}

func suffixValue(value string) string {
	domain := normalizeRuleSetDomain(value)
	if domain == "" {
		return ""
	}
	return "." + domain
}

// EncodeSource collapses parsed entries into at most one
// rule per match kind, deduplicated and sorted, so the stored payload — and its
// digest — stays stable when a provider only reorders its list.
func EncodeSource(entries []SourceRule) ([]byte, int, error) {
	merged := map[string][]string{}
	seen := map[string]map[string]struct{}{}
	total := 0
	for _, entry := range entries {
		for _, kind := range entryKinds {
			values, ok := entry[kind]
			if !ok {
				continue
			}
			if seen[kind] == nil {
				seen[kind] = map[string]struct{}{}
			}
			for _, value := range values {
				if _, exists := seen[kind][value]; exists {
					continue
				}
				seen[kind][value] = struct{}{}
				merged[kind] = append(merged[kind], value)
				total++
			}
		}
	}
	rules := make([]SourceRule, 0, len(entryKinds))
	for _, kind := range entryKinds {
		if len(merged[kind]) == 0 {
			continue
		}
		sort.Strings(merged[kind])
		rules = append(rules, SourceRule{kind: merged[kind]})
	}
	if total == 0 {
		return nil, 0, errors.New("规则集没有可发布的条目")
	}
	payload, err := json.MarshalIndent(map[string]any{
		"version": RuleSetVersion,
		"rules":   rules,
	}, "", "  ")
	if err != nil {
		return nil, 0, fmt.Errorf("编码规则集载荷失败：%w", err)
	}
	return append(payload, '\n'), total, nil
}

func Digest(payload []byte) string {
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:])
}

// EntryKinds returns a copy so callers cannot alter accepted source fields.
func EntryKinds() []string { return append([]string(nil), entryKinds...) }
