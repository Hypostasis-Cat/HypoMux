package policy

import (
	"net/netip"
	"testing"
)

// Pure address validation. No traffic is sent to these literals.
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
