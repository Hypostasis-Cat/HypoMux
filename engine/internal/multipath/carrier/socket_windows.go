package carrier

import (
	"errors"
	"net"

	"golang.org/x/sys/windows"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/netbind"
)

func bindInterface(lc *net.ListenConfig, nic *net.Interface) error {
	row := windows.MibIfRow2{InterfaceIndex: uint32(nic.Index)}
	if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row); err != nil {
		return err
	}
	// The low bit is MIB_IF_ROW2.HardwareInterface. Never use a TUN
	// interface, even if it has a lower metric than the selected uplink.
	if row.InterfaceAndOperStatusFlags&1 == 0 || (row.Type != windows.IF_TYPE_ETHERNET_CSMACD && row.Type != windows.IF_TYPE_IEEE80211) {
		return errors.New("the lab requires a physical Ethernet or Wi-Fi interface")
	}
	lc.Control = netbind.VerifiedIPv4(nic.Index)
	return nil
}
