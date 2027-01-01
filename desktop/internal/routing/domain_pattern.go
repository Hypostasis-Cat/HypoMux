package routing

import (
	"errors"
	"regexp"
	"strings"

	"golang.org/x/net/idna"
)

var (
	errInvalidDomainValue = errors.New("请输入有效域名，不要包含协议、端口或路径")
	errInvalidDomainLabel = errors.New("域名标签格式无效")
)

// DomainMatchPattern maps one saved domain rule value to sing-box matchers.
// Plain domains keep the historical exact + subdomain behavior. A leading
// wildcard ("*.example.com") matches subdomains only, and any other "*" glob
// is compiled to an anchored regular expression.
type DomainMatchPattern struct {
	Domains  []string
	Suffixes []string
	Regexes  []string
}

func domainGlobRegex(pattern string) string {
	var builder strings.Builder
	builder.WriteString("(?i)^")
	for _, r := range pattern {
		if r == '*' {
			builder.WriteString(".*")
			continue
		}
		builder.WriteString(regexp.QuoteMeta(string(r)))
	}
	builder.WriteString("$")
	return builder.String()
}

func CompileDomainPattern(value string) DomainMatchPattern {
	value = strings.ToLower(strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(value), "."), "."))
	if !strings.Contains(value, "*") {
		if value == "" {
			return DomainMatchPattern{}
		}
		return DomainMatchPattern{
			Domains:  []string{value},
			Suffixes: []string{"." + value},
		}
	}
	if rest, ok := strings.CutPrefix(value, "*."); ok && rest != "" && !strings.Contains(rest, "*") {
		return DomainMatchPattern{Suffixes: []string{"." + rest}}
	}
	return DomainMatchPattern{Regexes: []string{domainGlobRegex(value)}}
}

// DomainRuleMatches reports whether a concrete domain matches a saved domain
// rule value, including wildcard patterns.
func DomainRuleMatches(pattern, domain string) bool {
	pattern = strings.ToLower(strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(pattern), "."), "."))
	domain = strings.ToLower(strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(domain), "."), "."))
	if !strings.Contains(pattern, "*") {
		return domain == pattern || strings.HasSuffix(domain, "."+pattern)
	}
	matched, err := regexp.MatchString(domainGlobRegex(pattern), domain)
	return err == nil && matched
}

// DomainRulesOverlap reports whether two saved domain rule values can match the
// same hostname. Wildcard patterns are treated conservatively as overlapping
// any other domain rule.
func DomainRulesOverlap(left, right string) bool {
	if strings.Contains(left, "*") || strings.Contains(right, "*") {
		return true
	}
	left = strings.TrimPrefix(strings.ToLower(left), ".")
	right = strings.TrimPrefix(strings.ToLower(right), ".")
	return left == right || strings.HasSuffix(left, "."+right) || strings.HasSuffix(right, "."+left)
}

func normalizeDomainPattern(value string) (string, error) {
	value = strings.ToLower(strings.TrimSuffix(value, "."))
	if value == "" || len(value) > 253 || strings.ContainsAny(value, "/\\:\x00?#@ ") || isAddress(value) {
		return "", errInvalidDomainValue
	}
	labels := strings.Split(value, ".")
	for index, label := range labels {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", errInvalidDomainLabel
		}
		parts := strings.Split(label, "*")
		for partIndex, part := range parts {
			if part == "" {
				continue
			}
			ascii, err := idna.Lookup.ToASCII(part)
			if err != nil || len(ascii) > 63 {
				return "", errInvalidDomainLabel
			}
			parts[partIndex] = strings.ToLower(ascii)
		}
		label = strings.Join(parts, "*")
		if len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", errInvalidDomainLabel
		}
		labels[index] = label
	}
	normalized := strings.Join(labels, ".")
	if len(normalized) > 253 {
		return "", errInvalidDomainValue
	}
	return normalized, nil
}
