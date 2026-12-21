//go:build !windows

package subscription

import "net/url"

func systemRuleSetProxy() *url.URL { return nil }
