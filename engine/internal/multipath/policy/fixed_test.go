package policy

import (
	"net/netip"
	"testing"
)

// Pure address validation. No traffic is sent to these literals.
func TestDualStackTargets(t *testing.T) {
	node := netip.MustParseAddr("9.9.9.9")
	for _, host := range []string{"::", "::1", "::ffff:8.8.8.8", "64:ff9b::808:808", "2001::7", "2001:2::1", "2001:db8::1",
		"2002:808:808::7", "2620:4f:8000::1", "3fff::1", "fc00::1", "fe80::1", "ff02::1", "2400:3200::1%1", "10.0.0.1"} {
		dst := netip.AddrPortFrom(netip.MustParseAddr(host), 443)
		if DualAddress(dst) || DualTarget(node, dst) == nil {
			t.Fatal("special target", host)
		}
	}
	ip := netip.MustParseAddr("2400:3200::1")
	for _, port := range []uint16{0, 22, 53, 80, 443, 1023, 1024, 65535} {
		dst := netip.AddrPortFrom(ip, port)
		want := port == 80 || port == 443 || port >= 1024
		if DualAddress(dst) != want || PublicAddress(dst) {
			t.Fatal("wrong port or grant", dst)
		}
	}
}

func TestSpecialTargets(t *testing.T) {
	node := netip.MustParseAddr("9.9.9.9")
	for _, host := range []string{"0.0.0.0", "0.1.2.3", "10.0.0.1", "100.100.100.200", "127.1.1.1", "168.63.129.16", "169.254.169.254", "172.30.0.1",
		"192.0.0.10", "192.0.2.9", "192.31.196.4", "192.52.193.22", "192.88.99.99", "192.168.0.1", "192.175.48.2", "198.19.255.254", "198.51.100.2",
		"203.0.113.2", "224.0.0.1", "240.0.0.1", "255.255.255.255", "::1", "::ffff:127.0.0.1", "::ffff:1.2.3.4", "9.9.9.9"} {
		if err := PublicTarget(node, netip.AddrPortFrom(netip.MustParseAddr(host), 8443)); err == nil {
			t.Fatal("unsafe target", host)
		}
	}
	for _, p := range []uint16{0, 22, 25, 53, 445} {
		if err := PublicTarget(node, netip.AddrPortFrom(netip.MustParseAddr("1.1.1.1"), p)); err == nil {
			t.Fatal("port", p)
		}
	}
	if err := PublicTarget(node, netip.MustParseAddrPort("1.1.1.1:443")); err != nil {
		t.Fatal(err)
	}
}
