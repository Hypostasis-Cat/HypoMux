//go:build windows

package subscription

import (
	"net/url"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/systemproxy"
)

func systemRuleSetProxy() *url.URL {
	return parseSystemProxyServer(systemproxy.UpstreamServer())
}
