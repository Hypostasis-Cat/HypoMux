//go:build !windows

package services

import (
	"net"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
)

func adapterPlatformMetadata() map[int]adapters.Metadata {
	return map[int]adapters.Metadata{}
}

func adapterInventory(interfaces []net.Interface) (map[int]adapters.Metadata, error) {
	metadata := make(map[int]adapters.Metadata)
	for _, item := range interfaces {
		if item.Flags&net.FlagUp == 0 || item.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, addressErr := item.Addrs()
		if addressErr != nil {
			continue
		}
		var ipv4, ipv6 string
		prefixLength := 0
		for _, address := range addresses {
			ip, network, parseErr := net.ParseCIDR(address.String())
			if parseErr != nil || ip.IsLoopback() || ip.IsUnspecified() {
				continue
			}
			if value := ip.To4(); value != nil {
				if value[0] == 169 && value[1] == 254 {
					continue
				}
				if ipv4 == "" {
					ipv4 = value.String()
					if ones, bits := network.Mask.Size(); bits == 32 {
						prefixLength = ones
					}
				}
			} else if !ip.IsLinkLocalUnicast() && !ip.IsMulticast() && !ip.IsPrivate() && ipv6 == "" {
				// Without platform metadata there is no IPv6 gateway to prove that
				// a unique local address (fc00::/7) reaches the Internet.
				ipv6 = ip.String()
			}
		}

		metadata[item.Index] = adapters.Metadata{
			Metric: -1, AutoMetric: true, IPv6Metric: -1, IPv6AutoMetric: true,
			IPv6IfIndex: item.Index, PreferredIPv4: ipv4, IPv4PrefixLength: prefixLength, PreferredIPv6: ipv6,
		}
	}
	return metadata, nil
}
