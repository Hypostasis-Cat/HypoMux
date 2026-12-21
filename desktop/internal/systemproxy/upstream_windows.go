//go:build windows

package systemproxy

import (
	"os"

	"golang.org/x/sys/windows/registry"
)

func currentValues() proxyRegistryValues {
	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsPath, registry.QUERY_VALUE)
	if err != nil {
		return proxyRegistryValues{}
	}
	defer key.Close()
	values, err := readProxyRegistry(key)
	if err != nil {
		return proxyRegistryValues{}
	}
	return values
}

// CurrentServer reports the Windows setting actually in effect.
func CurrentServer() string {
	current := currentValues()
	if !current.HasEnable || current.Enable == 0 || !current.HasServer {
		return ""
	}
	return current.Server
}

// UpstreamServer looks through this session's local listener for the
// pre-existing proxy used to refresh rule subscriptions.
func UpstreamServer() string {
	current := currentValues()
	return upstream(current, func() (proxyRegistryValues, bool) {
		data, err := os.ReadFile(proxyMarkerPath())
		if err != nil {
			return proxyRegistryValues{}, false
		}
		marker, err := decodeProxyMarker(data)
		if err != nil || marker.OwnedServer != current.Server {
			return proxyRegistryValues{}, false
		}
		return proxyOriginalValues(marker), true
	})
}

func upstream(current proxyRegistryValues, original func() (proxyRegistryValues, bool)) string {
	if !current.HasEnable || current.Enable == 0 || !current.HasServer {
		return ""
	}
	if !hypoMuxProxyServerPattern.MatchString(current.Server) {
		return current.Server
	}
	previous, ok := original()
	if !ok || !previous.HasEnable || previous.Enable == 0 || !previous.HasServer || hypoMuxProxyServerPattern.MatchString(previous.Server) {
		return ""
	}
	return previous.Server
}
