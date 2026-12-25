package services

import (
	"fmt"
	"maps"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// Build matchers independently of routing priority. sing-box still knows
// the process identity here. A limited TCP route carries a fixed class ID,
// not an executable path or a PID guessed after connection establishment.
func localApplicationRoutes(policy config.LocalPolicy, fallback string, port int) ([]any, []any, error) {
	if err := policy.Validate(fallback); err != nil {
		return nil, nil, err
	}
	var rules, out []any
	for i, app := range policy.Apps {
		rule := func(tag string) map[string]any {
			r := map[string]any{"process_name": []string{app.Process}, "outbound": tag}
			if app.Port > 0 {
				r["port"] = []int{app.Port}
			}
			if app.Domain != "" {
				r["domain"] = []string{strings.ToLower(app.Domain)}
			}
			return r
		}
		if app.Download > 0 || app.Upload > 0 {
			tag := fmt.Sprintf("app-%d", i)
			socks := socksOutbound(tag, port)
			socks["username"] = tag
			socks["password"] = "local-rate"
			out = append(out, socks)
			tcp := rule(tag)
			tcp["network"] = "tcp"
			rules = append(rules, tcp)
		}
		rules = append(rules, rule("aggregation"))
	}
	return rules, out, nil
}

// Preserve the order of the compiled routes, including logical bypass rules
// and live rule-set references. Refine only aggregation actions with a TCP
// class, immediately before the matching action. Earlier terminal rules still
// win, and a miss (including UDP) still falls through to the original route.
func applyApplicationRoutes(routes, apps []any, fallback string, onlyApps bool) []any {
	if len(apps) == 0 {
		return routes
	}
	result := make([]any, 0, len(routes)+len(apps))
	for _, raw := range routes {
		parent, ok := raw.(map[string]any)
		if ok && parent["outbound"] == "aggregation" {
			match := maps.Clone(parent)
			delete(match, "outbound")
			for _, item := range apps {
				app := item.(map[string]any)
				if app["network"] != "tcp" {
					continue
				}
				tag := app["outbound"]
				predicate := maps.Clone(app)
				delete(predicate, "outbound")
				result = append(result, map[string]any{
					"type": "logical", "mode": "and", "rules": []any{match, predicate}, "outbound": tag,
				})
			}
		}
		result = append(result, raw)
	}
	// Only an explicit allowlist can opt unmatched applications into aggregation
	// under a direct default. Never supersede a pinned or rejecting default.
	if fallback == "aggregation" || (onlyApps && fallback == "direct") {
		result = append(result, apps...)
	}
	return result
}
