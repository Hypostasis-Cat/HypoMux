package carrier

import (
	"math/bits"
	"net"
	"net/netip"
	"testing"

	"golang.org/x/sys/windows"
)

// Bind and inspect the actual socket, without sending a single packet.
// CI machines with only virtual adapters cannot exercise this test.
func TestWindowsPhysicalSocketBinding(t *testing.T) {
	nics, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, nic := range nics {
		if nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
			continue
		}
		row := windows.MibIfRow2{InterfaceIndex: uint32(nic.Index)}
		if windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row) != nil || row.InterfaceAndOperStatusFlags&1 == 0 ||
			(row.Type != windows.IF_TYPE_ETHERNET_CSMACD && row.Type != windows.IF_TYPE_IEEE80211) {
			continue
		}
		addrs, err := nic.Addrs()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range addrs {
			p, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			src := Source{Index: nic.Index, IP: p.Addr()}
			if !validSource(src) {
				continue
			}
			conn, err := src.listen(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if conn.LocalAddr().(*net.UDPAddr).AddrPort().Addr() != src.IP {
				t.Fatal("source IP changed")
			}
			raw, err := conn.(*net.UDPConn).SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			var index int
			var readErr error
			if err = raw.Control(func(fd uintptr) { index, readErr = windows.GetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, 31) }); err != nil {
				t.Fatal(err)
			}
			if readErr != nil || (index != src.Index && int(bits.ReverseBytes32(uint32(index))) != src.Index) {
				t.Fatal("IP_UNICAST_IF mismatch", readErr)
			}
			checked++
			break
		}
	}
	if checked == 0 {
		t.Skip("no active physical IPv4 adapters")
	}
	t.Logf("verified %d distinct physical IPv4 bindings, no datagrams sent", checked)
}
