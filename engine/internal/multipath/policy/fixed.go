// Package policy restricts gateway egress to external IPv4 services.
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

// PublicNode checks the advertised address, which may be behind cloud NAT.
func PublicNode(a netip.Addr) bool {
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

var ErrTarget = errors.New("target is not an allowed external service")

// PublicAddress is a fast address-only filter. The gateway must additionally
// check PublicTarget before opening a socket to a new destination.
func PublicAddress(target netip.AddrPort) bool {
	return PublicNode(target.Addr()) && (target.Port() >= 1024 || target.Port() == 443 || target.Port() == 80)
}

// PublicTarget must be rechecked before each dial. The operator supplies
// the public node address explicitly because it may be behind cloud NAT.
func PublicTarget(node netip.Addr, target netip.AddrPort) error {
	if !PublicAddress(target) {
		return ErrTarget
	}
	return external(node, target)
}

// Keep v1/v2 restricted to IPv4. Only an explicit dual grant admits
// native public unicast in 2000::/3. Conservatively omit the special
// IPv6 ranges in the IANA registry, including their anycast exceptions.
var global6 = netip.MustParsePrefix("2000::/3")
var special6 = []netip.Prefix{
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3fff::/20"),
}

func DualAddress(target netip.AddrPort) bool {
	ip := target.Addr()
	if ip.Is4() {
		return PublicAddress(target)
	}
	if ip.Zone() != "" || !global6.Contains(ip) || (target.Port() < 1024 && target.Port() != 443 && target.Port() != 80) {
		return false
	}
	for _, p := range special6 {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func DualTarget(node netip.Addr, target netip.AddrPort) error {
	if !DualAddress(target) {
		return ErrTarget
	}
	return external(node, target)
}

func external(node netip.Addr, target netip.AddrPort) error {
	if !PublicNode(node) || target.Addr() == node {
		return ErrTarget
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return ErrTarget
	}
	for _, addr := range local {
		var ip net.IP
		switch a := addr.(type) {
		case *net.IPNet:
			ip = a.IP
		case *net.IPAddr:
			ip = a.IP
		default:
			return ErrTarget
		}
		if ip.Equal(net.IP(target.Addr().AsSlice())) {
			return ErrTarget
		}
	}
	return nil
}
