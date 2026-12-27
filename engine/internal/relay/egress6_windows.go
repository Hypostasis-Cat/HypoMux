package relay

import (
	"errors"
	"net"
	"syscall"

	"golang.org/x/sys/windows"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/netbind"
)

func egress6Control(nic *net.Interface) (socketControl, error) {
	row := windows.MibIfRow2{InterfaceIndex: uint32(nic.Index)}
	if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row); err != nil {
		return nil, err
	}
	// net.Interface.Index may be the IPv4 index. Resolve the IPv6 index
	// from this adapter's LUID for each new socket, including after a rejoin.
	return func(network, address string, raw syscall.RawConn) error {
		ip := windows.MibIpInterfaceRow{Family: windows.AF_INET6, InterfaceLuid: row.InterfaceLuid}
		if err := windows.GetIpInterfaceEntry(&ip); err != nil {
			return err
		}
		if ip.InterfaceIndex == 0 {
			return errors.New("interface has no IPv6 index")
		}
		return netbind.Interface(int(ip.InterfaceIndex), true)(network, address, raw)
	}, nil
}
