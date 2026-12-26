package carrier

import (
	"net/netip"
	"testing"
)

func TestRejectImplicitOrDuplicatePaths(t *testing.T) {
	node := netip.MustParseAddrPort("192.0.2.1:7443")
	a := Source{7, netip.MustParseAddr("10.20.0.10")}
	b := Source{10, netip.MustParseAddr("10.30.0.10")}
	l := Source{0, netip.MustParseAddr("127.0.0.1")}
	if err := Validate([]Source{a, b}, node); err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]Source{
		nil, {a, a}, {a, {7, b.IP}}, {a, {10, a.IP}}, {{0, b.IP}}, {l}, {{1, l.IP}},
		{{7, netip.MustParseAddr("198.18.0.1")}}, {{7, netip.MustParseAddr("169.254.1.9")}}, {{7, netip.MustParseAddr("::1")}},
	} {
		if Validate(paths, node) == nil {
			t.Fatal("invalid source selection", paths)
		}
	}
	if Validate([]Source{a}, netip.MustParseAddrPort("198.18.0.2:7443")) == nil {
		t.Fatal("virtual node accepted")
	}
	if _, err := (Source{1 << 30, a.IP}).listen(t.Context()); err == nil {
		t.Fatal("lost adapter fell back to default")
	}
}
