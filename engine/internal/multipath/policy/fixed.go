// Package policy restricts the optional single TCP origin. DNS, destination
// lists, client-selected targets and arbitrary outbound forwarding are not
// part of this profile.
package policy

import (
	"errors"
	"net"
	"net/netip"
)

// Conservative union of the IANA IPv4 Special-Purpose Address Registry,
// multicast, and infrastructure virtual addresses. Intentionally excludes
// the globally reachable exceptions inside these ranges too.
var special = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"),
}

func public(a netip.Addr) bool {
	if !a.Is4() || !a.IsGlobalUnicast() {
		return false
	}
	for _, p := range special {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

var ErrTarget = errors.New("fixed target is not an allowed external IPv4 service")

// PublicTarget must be rechecked before each dial. The operator supplies
// the public node address explicitly because it may be behind cloud NAT.
func PublicTarget(node netip.Addr, target netip.AddrPort) error {
	if !public(node) || !public(target.Addr()) || target.Addr() == node ||
		(target.Port() < 1024 && target.Port() != 443 && target.Port() != 80) {
		return ErrTarget
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return ErrTarget
	}
	for _, addr := range local {
		if a, ok := addr.(*net.IPNet); ok && a.IP.Equal(net.IP(target.Addr().AsSlice())) {
			return ErrTarget
		}
	}
	return nil
}
