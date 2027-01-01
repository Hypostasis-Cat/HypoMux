//go:build windows

package services

import (
	"errors"
	"net/netip"
	"strconv"
	"unsafe"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"golang.org/x/sys/windows"
)

// adapterPlatformMetadata reads the IP Helper tables in-process. The previous
// implementation launched PowerShell/Get-NetIPConfiguration for every list,
// which made the first page load and the five-second adapter refresh visibly
// block for seconds.
func adapterPlatformMetadata() map[int]adapters.Metadata {
	return windowsAdapterMetadata(nil)
}

func windowsAdapterMetadata(skipped map[uint64]skippedSources) map[int]adapters.Metadata {
	const flags = windows.GAA_FLAG_INCLUDE_GATEWAYS |
		windows.GAA_FLAG_SKIP_ANYCAST |
		windows.GAA_FLAG_SKIP_MULTICAST

	size := uint32(15 * 1024)
	var buffer []byte
	var first *windows.IpAdapterAddresses
	for attempt := 0; attempt < 3; attempt++ {
		buffer = make([]byte, size)
		first = (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0]))
		err := windows.GetAdaptersAddresses(
			windows.AF_UNSPEC,
			flags,
			0,
			first,
			&size,
		)
		if err == nil {
			break
		}
		if !errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			return map[int]adapters.Metadata{}
		}
		first = nil
	}
	if first == nil {
		return map[int]adapters.Metadata{}
	}

	result := make(map[int]adapters.Metadata)
	for current := first; current != nil; current = current.Next {
		if current.IfIndex == 0 && current.Ipv6IfIndex == 0 {
			continue
		}
		details := adapters.Metadata{
			IsTunnel:       current.IfType == windows.IF_TYPE_TUNNEL,
			Description:    windows.UTF16PtrToString(current.Description),
			Metric:         int(current.Ipv4Metric),
			AutoMetric:     true,
			IPv6IfIndex:    int(current.Ipv6IfIndex),
			IPv6Metric:     int(current.Ipv6Metric),
			IPv6AutoMetric: true,
		}
		// AdapterName is the network interface GUID. FriendlyName may change,
		// an interface index may be reused, and an IP is only a current binding.
		if current.AdapterName != nil {
			if guid, parseErr := windows.GUIDFromString(windows.BytePtrToString(current.AdapterName)); parseErr == nil && guid != (windows.GUID{}) {
				details.StableID = guid.String()
			}
		}
		details.Alias = windows.UTF16PtrToString(current.FriendlyName)
		switch current.IfType {
		case windows.IF_TYPE_IEEE80211:
			details.Kind = "wifi"
		case windows.IF_TYPE_ETHERNET_CSMACD:
			details.Kind = "ethernet"
		}
		for gateway := current.FirstGatewayAddress; gateway != nil; gateway = gateway.Next {
			if ip := gateway.Address.IP(); ip != nil {
				if ipv4 := ip.To4(); ipv4 != nil && !ipv4.IsUnspecified() {
					details.Gateway = ipv4.String()
					break
				}
			}
		}
		for gateway := current.FirstGatewayAddress; gateway != nil; gateway = gateway.Next {
			if ip := gateway.Address.IP(); ip != nil && ip.To4() == nil && !ip.IsUnspecified() {
				details.IPv6Gateway = ip.String()
				if ip.IsLinkLocalUnicast() {
					details.IPv6Gateway += "%" + strconv.Itoa(details.IPv6IfIndex)
				}
				break
			}
		}
		// Resolve both sources from this same interface snapshot after
		// enumerating the gateways. No per-NIC address enumeration is needed.
		excluded := skipped[current.Luid]
		// An unplugged NIC can retain its DHCP lease. Keep its GUID for
		// identity matching, but do not schedule the retained address.
		if current.OperStatus == windows.IfOperStatusUp {
			details.PreferredIPv4, details.IPv4PrefixLength = preferredIPv4Source(current.FirstUnicastAddress, details.Gateway, excluded)
			details.PreferredIPv6 = preferredIPv6Source(current.FirstUnicastAddress, details.IPv6Gateway != "", excluded)
		}
		seenDNS := make(map[string]struct{})
		for server := current.FirstDnsServerAddress; server != nil; server = server.Next {
			ip := server.Address.IP()
			if ip == nil {
				continue
			}
			if ip.IsUnspecified() || ip.IsMulticast() {
				continue
			}
			value := ip.String()
			if ip.IsLinkLocalUnicast() && ip.To4() == nil {
				value += "%" + strconv.Itoa(details.IPv6IfIndex)
			}
			if _, exists := seenDNS[value]; exists {
				continue
			}
			seenDNS[value] = struct{}{}
			details.DNSServers = append(details.DNSServers, value)
		}
		row := windows.MibIpInterfaceRow{
			Family:         windows.AF_INET,
			InterfaceLuid:  current.Luid,
			InterfaceIndex: current.IfIndex,
		}
		if current.IfIndex != 0 && windows.GetIpInterfaceEntry(&row) == nil {
			details.Metric = int(row.Metric)
			details.AutoMetric = row.UseAutomaticMetric != 0
		}
		if current.Ipv6IfIndex != 0 {
			row6 := windows.MibIpInterfaceRow{Family: windows.AF_INET6, InterfaceLuid: current.Luid, InterfaceIndex: current.Ipv6IfIndex}
			if err := windows.GetIpInterfaceEntry(&row6); err == nil {
				details.IPv6Metric = int(row6.Metric)
				details.IPv6AutoMetric = row6.UseAutomaticMetric != 0
			}
			result[int(current.Ipv6IfIndex)] = details
		}
		if current.IfIndex != 0 {
			result[int(current.IfIndex)] = details
		}
	}
	return result
}

func preferredIPv6Source(first *windows.IpAdapterUnicastAddress, hasIPv6Gateway bool, skipped skippedSources) string {
	var preferred netip.Addr
	preferredPriority := 4
	for address := first; address != nil; address = address.Next {
		ip := usableSource(address, skipped)
		if !ip.Is6() {
			continue
		}
		// A unique local address (fc00::/7) only reaches the Internet through a
		// router that advertises an IPv6 default route (NAT66/NPTv6). Routers
		// that hand out a ULA prefix without IPv6 uplink leave Windows with no
		// ::/0 on this interface, so every bound dial fails with WSAENETUNREACH
		// and the adapter is wrongly reported as IPv6-capable.
		if ip.IsPrivate() && !hasIPv6Gateway {
			continue
		}
		// Binding the Core to a rotating privacy address needlessly retires
		// live connections when a stable preferred address is still available.
		// Public reachability takes precedence; temporary addresses remain a
		// valid fallback when no stable address exists in the same scope.
		priority := 0
		if ip.IsPrivate() {
			priority += 2
		}
		if address.SuffixOrigin == windows.IpSuffixOriginRandom {
			priority++
		}
		if !preferred.IsValid() || priority < preferredPriority || (priority == preferredPriority && ip.String() < preferred.String()) {
			preferred = ip
			preferredPriority = priority
		}
	}
	if !preferred.IsValid() {
		return ""
	}
	return preferred.String()
}
