//go:build windows

package services

import (
	"net/netip"
	"syscall"
	"testing"
	"unsafe"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"golang.org/x/sys/windows"
)

func sourceFixture(addr string, bits uint8, next *windows.IpAdapterUnicastAddress) *windows.IpAdapterUnicastAddress {
	raw := new(syscall.RawSockaddrAny)
	ip := netip.MustParseAddr(addr)
	socket := windows.SocketAddress{Sockaddr: raw}
	if ip.Is4() {
		v4 := (*windows.RawSockaddrInet4)(unsafe.Pointer(raw))
		v4.Family, v4.Addr = windows.AF_INET, ip.As4()
		socket.SockaddrLength = int32(unsafe.Sizeof(*v4))
	} else {
		v6 := (*windows.RawSockaddrInet6)(unsafe.Pointer(raw))
		v6.Family, v6.Addr = windows.AF_INET6, ip.As16()
		socket.SockaddrLength = int32(unsafe.Sizeof(*v6))
	}
	return &windows.IpAdapterUnicastAddress{Address: socket, OnLinkPrefixLength: bits, ValidLifetime: 3600, PreferredLifetime: 3600, DadState: windows.IpDadStatePreferred, Next: next}
}

func TestWindowsIPv4ReorderKeepsWorkingBinding(t *testing.T) {
	pick := func(a, b string) AdapterView {
		source, prefix := preferredIPv4Source(sourceFixture(a, 24, sourceFixture(b, 24, nil)), "192.0.2.1", nil)
		return AdapterView{ID: "card", Name: "Ethernet", Address: source, PrefixLength: prefix, Operational: true, Selected: true, IfIndex: 7}
	}
	old, next := pick("192.0.2.4", "192.0.2.9"), pick("192.0.2.9", "192.0.2.4")
	delta, err := adapters.DiffBindings([]AdapterView{old}, []AdapterView{next})
	if err != nil || !delta.Empty() || next.Address != "192.0.2.4" || next.PrefixLength != 24 {
		t.Fatalf("address order changed binding: %v %v %v", old, next, err)
	}
}

func TestWindowsIPv4PrefersUsableGatewaySubnetThenDHCP(t *testing.T) {
	auto := sourceFixture("192.0.2.24", 24, nil)
	auto.SuffixOrigin = windows.IpSuffixOriginDhcp
	first := sourceFixture("192.0.2.9", 25, auto)
	first = sourceFixture("10.0.0.1", 16, first)
	for _, tc := range []struct {
		gateway, want string
		bits          int
	}{
		{"192.0.2.1", "192.0.2.24", 24},
		{"10.0.0.254", "10.0.0.1", 16},
		{"", "192.0.2.24", 24},
	} {
		ip, mask := preferredIPv4Source(first, tc.gateway, nil)
		if ip != tc.want || mask != tc.bits {
			t.Fatal(tc, ip, mask)
		}
	}
	auto.PreferredLifetime = 0
	ip, mask := preferredIPv4Source(first, "192.0.2.1", nil)
	if ip != "192.0.2.9" || mask != 25 {
		t.Fatal(ip, mask)
	}
	point := sourceFixture("192.0.2.24", 32, nil)
	if ip, mask = preferredIPv4Source(point, "", nil); ip != "192.0.2.24" || mask != 32 {
		t.Fatal(ip, mask)
	}
}

func TestWindowsIPv4RejectsUnusableSources(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "169.254.1.2", "0.0.0.0", "255.255.255.255", "224.0.0.2", "2001:db8::1"} {
		if ip, bits := preferredIPv4Source(sourceFixture(addr, 24, nil), "", nil); ip != "" || bits != 0 {
			t.Fatal(ip, bits)
		}
	}
	for _, edit := range []func(*windows.IpAdapterUnicastAddress){
		func(a *windows.IpAdapterUnicastAddress) { a.DadState = windows.IpDadStateTentative },
		func(a *windows.IpAdapterUnicastAddress) { a.DadState = windows.IpDadStateDeprecated },
		func(a *windows.IpAdapterUnicastAddress) { a.DadState = windows.IpDadStateDuplicate },
		func(a *windows.IpAdapterUnicastAddress) { a.ValidLifetime = 0 },
		func(a *windows.IpAdapterUnicastAddress) { a.PreferredLifetime = 0 },
		func(a *windows.IpAdapterUnicastAddress) { a.OnLinkPrefixLength = 255 },
	} {
		candidate := sourceFixture("192.0.2.1", 24, nil)
		edit(candidate)
		if ip, _ := preferredIPv4Source(candidate, "", nil); ip != "" {
			t.Fatal(ip)
		}
	}
}

func TestWindowsSkipAsSourceIsScopedToAdapterAndFamily(t *testing.T) {
	rows := make([]windows.MibUnicastIpAddressRow, 3)
	for i := range rows {
		rows[i].InterfaceLuid = 72
		rows[i].SkipAsSource = 1
	}
	a := (*windows.RawSockaddrInet4)(unsafe.Pointer(&rows[0].Address))
	a.Family, a.Addr = windows.AF_INET, netip.MustParseAddr("192.0.2.1").As4()
	rows[1].Address = windows.RawSockaddrInet6{Family: windows.AF_INET6, Addr: netip.MustParseAddr("2001:db8::1").As16()}
	rows[2].SkipAsSource = 0
	rows[2].Address = windows.RawSockaddrInet6{Family: windows.AF_INET6, Addr: netip.MustParseAddr("2001:db8::2").As16()}
	first := sourceFixture("192.0.2.1", 24, sourceFixture("2001:db8::1", 64, sourceFixture("2001:db8::2", 64, nil)))
	skipped := sourceRestrictions(rows)
	if ip, _ := preferredIPv4Source(first, "", skipped[72]); ip != "" {
		t.Fatal(ip)
	}
	if ip := preferredIPv6Source(first, true, skipped[72]); ip != "2001:db8::2" {
		t.Fatal(ip)
	}
	if ip, _ := preferredIPv4Source(first, "", skipped[73]); ip != "192.0.2.1" {
		t.Fatal(ip)
	}
	if ip := preferredIPv6Source(first, true, skipped[73]); ip != "2001:db8::1" {
		t.Fatal(ip)
	}
}

func BenchmarkWindowsAdapterInventory(b *testing.B) {
	inventory := NewAdapterService(config.Open(b.TempDir(), config.Autostart{}))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		links, err := inventory.List()
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(len(links)), "adapters/op")
	}
}
