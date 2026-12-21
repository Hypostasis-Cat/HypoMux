//go:build windows

package services

import (
	"fmt"
	"net"
	"net/netip"
	"unsafe"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"golang.org/x/sys/windows"
)

// IP_ADAPTER_UNICAST_ADDRESS does not expose SkipAsSource. Read that flag
// once for all interfaces, keyed by LUID so a reused index cannot inherit it.
type skippedSources map[netip.Addr]bool

func adapterInventory(_ []net.Interface) (map[int]adapters.Metadata, error) {
	var table *windows.MibUnicastIpAddressTable
	if err := windows.GetUnicastIpAddressTable(windows.AF_UNSPEC, &table); err != nil {
		return nil, fmt.Errorf("读取网卡源地址状态失败：%w", err)
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	skipped := sourceRestrictions(unsafe.Slice(&table.Table[0], table.NumEntries))
	return windowsAdapterMetadata(skipped), nil
}

func sourceRestrictions(rows []windows.MibUnicastIpAddressRow) map[uint64]skippedSources {
	skipped := make(map[uint64]skippedSources)
	for i := range rows {
		row := &rows[i]
		if row.SkipAsSource == 0 {
			continue
		}
		var ip netip.Addr
		switch row.Address.Family {
		case windows.AF_INET:
			// Address is a SOCKADDR_INET union.
			ip = netip.AddrFrom4((*windows.RawSockaddrInet4)(unsafe.Pointer(&row.Address)).Addr)
		case windows.AF_INET6:
			ip = netip.AddrFrom16(row.Address.Addr)
		default:
			continue
		}
		if skipped[row.InterfaceLuid] == nil {
			skipped[row.InterfaceLuid] = make(skippedSources)
		}
		skipped[row.InterfaceLuid][ip] = true
	}
	return skipped
}

func usableSource(address *windows.IpAdapterUnicastAddress, skipped skippedSources) netip.Addr {
	if address.DadState != windows.IpDadStatePreferred || address.ValidLifetime == 0 || address.PreferredLifetime == 0 {
		return netip.Addr{}
	}
	ip, ok := netip.AddrFromSlice(address.Address.IP())
	if !ok || !ip.IsGlobalUnicast() || ip.Is4In6() || skipped[ip] {
		return netip.Addr{}
	}
	return ip
}

// A second address appearing first is not a rebind. Prefer the subnet of
// the current gateway, then DHCP, then the lowest address for stable ties.
// A point-to-point link or a NIC without a gateway remains eligible.
func preferredIPv4Source(first *windows.IpAdapterUnicastAddress, gateway string, skipped skippedSources) (string, int) {
	via, _ := netip.ParseAddr(gateway)
	var best netip.Addr
	var prefix, score int
	for p := first; p != nil; p = p.Next {
		if p.OnLinkPrefixLength > 32 {
			continue
		}
		ip := usableSource(p, skipped)
		if !ip.Is4() {
			continue
		}
		bits := int(p.OnLinkPrefixLength)
		priority := 0
		if via.IsValid() && bits > 0 && netip.PrefixFrom(ip, bits).Contains(via) {
			priority += 2
		}
		if p.SuffixOrigin == windows.IpSuffixOriginDhcp || p.PrefixOrigin == windows.IpPrefixOriginDhcp {
			priority++
		}
		if !best.IsValid() || priority > score || priority == score && ip.Less(best) {
			best, prefix, score = ip, bits, priority
		}
	}
	if !best.IsValid() {
		return "", 0
	}
	return best.String(), prefix
}
