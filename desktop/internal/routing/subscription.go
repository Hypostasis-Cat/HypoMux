package routing

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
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

// ParseSubscription accepts the two provider formats the ecosystem
// publishes: a sing-box source rule-set (JSON, detected by its leading brace)
// and a Clash rule provider (YAML payload list). Format detection runs on the
// payload itself so a mislabelled Content-Type cannot break ingestion.
func ParseSubscription(body []byte) (Subscription, error) {
	if !utf8.Valid(body) {
		return Subscription{}, errors.New("订阅内容不是有效的 UTF-8 文本")
	}
	if strings.HasPrefix(strings.TrimLeft(string(body), " \t\r\n"), "{") {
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

// parseClashProviderSubscription reads the flat `payload:` list of a Clash rule
// provider. The format is line-oriented YAML, so a tolerant line parser covers
// everything real providers ship without pulling in a YAML dependency.
func parseClashProviderSubscription(body []byte) (Subscription, error) {
	lines := strings.Split(string(body), "\n")
	start := -1
	for index, line := range lines {
		if trimmed := strings.TrimRight(line, "\r"); trimmed == "payload:" {
			start = index + 1
			break
		}
	}
	if start < 0 {
		return Subscription{}, errors.New("订阅内容不是有效的 Clash 规则负载（缺少 payload 列表）")
	}
	result := Subscription{Format: RuleSetFormatClashProvider, Rules: []SourceRule{}}
	for _, line := range lines[start:] {
		item := strings.TrimSpace(strings.TrimRight(line, "\r"))
		if item == "" || strings.HasPrefix(item, "#") || strings.HasPrefix(item, "//") {
			continue
		}
		item = strings.TrimSpace(strings.TrimPrefix(item, "-"))
		item = strings.Trim(strings.TrimSpace(item), `"'`)
		if item == "" {
			continue
		}
		entry, ok := externalEntryFromClashItem(item)
		if !ok {
			result.Ignored++
			continue
		}
		result.Rules = append(result.Rules, entry)
		result.Entries++
	}
	if result.Entries == 0 {
		return Subscription{}, errors.New("订阅 payload 中没有可用的域名或 IP 条目")
	}
	return result, nil
}

func externalEntryFromClashItem(item string) (SourceRule, bool) {
	upper := strings.ToUpper(item)
	switch {
	case strings.HasPrefix(upper, "DOMAIN-SUFFIX,"):
		return singleKindEntry("domain_suffix", normalizeRuleSetDomain(item[len("DOMAIN-SUFFIX,"):]))
	case strings.HasPrefix(upper, "DOMAIN,"):
		return singleKindEntry("domain", normalizeRuleSetDomain(item[len("DOMAIN,"):]))
	case strings.HasPrefix(upper, "DOMAIN-KEYWORD,"):
		return singleKindEntry("domain_keyword", normalizeRuleSetDomain(item[len("DOMAIN-KEYWORD,"):]))
	case strings.HasPrefix(upper, "DOMAIN-REGEX,"):
		return singleKindEntry("domain_regex", strings.TrimSpace(item[len("DOMAIN-REGEX,"):]))
	case strings.HasPrefix(upper, "IP-CIDR6,"), strings.HasPrefix(upper, "IP-CIDR,"):
		value := item[strings.Index(item, ",")+1:]
		// Trailing options such as `no-resolve` are irrelevant for routing.
		if index := strings.Index(value, ","); index >= 0 {
			value = value[:index]
		}
		value = strings.TrimSpace(value)
		if _, err := netip.ParsePrefix(value); err != nil {
			return nil, false
		}
		return singleKindEntry("ip_cidr", value)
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
	value = strings.ToLower(strings.TrimSpace(strings.Trim(value, ".")))
	if value == "" || strings.ContainsAny(value, " \t/\\") || !utf8.ValidString(value) {
		return ""
	}
	return value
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
