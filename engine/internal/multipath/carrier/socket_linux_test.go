package carrier

import (
	"errors"
	"net"
	"net/netip"
	"testing"

	"golang.org/x/sys/unix"
)

// No outgoing datagram is required to check SO_BINDTODEVICE. A container
// may only expose loopback, or lack permission to select the device.
func TestLinuxDeviceSocket(t *testing.T) {
	nics, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, nic := range nics {
		if nic.Flags&net.FlagUp == 0 || nic.Flags&(net.FlagPointToPoint|net.FlagLoopback) != 0 || len(nic.HardwareAddr) == 0 {
			continue
		}
		addresses, err := nic.Addrs()
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range addresses {
			prefix, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			source := Source{Index: nic.Index, IP: prefix.Addr()}
			if !validSource(source) {
				continue
			}
			socket, err := source.listen(t.Context())
			if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
				t.Skip("device binding denied by host")
			}
			if err != nil {
				t.Fatal(err)
			}
			defer socket.Close()
			if socket.LocalAddr().(*net.UDPAddr).AddrPort().Addr() != source.IP {
				t.Fatal("wrong source")
			}
			return
		}
	}
	t.Skip("no non-loopback IPv4 device")
}
