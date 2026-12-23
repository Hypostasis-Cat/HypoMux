//go:build windows

package services

import (
	"unsafe"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"golang.org/x/sys/windows"
)

var (
	getIfEntry2ExProc = iphlpapiDLL.NewProc("GetIfEntry2Ex")
	getIfEntry2Proc   = iphlpapiDLL.NewProc("GetIfEntry2")
)

// x/sys resolves GetIfEntry2Ex with MustFind. Probe first so a missing
// export cannot take down the Agent, including during TUN route discovery.
// Both APIs return the same 64-bit MIB_IF_ROW2, unlike legacy GetIfEntry.
func readInterfaceRow(level uint32, row *windows.MibIfRow2) error {
	if getIfEntry2ExProc.Find() == nil {
		index, luid := row.InterfaceIndex, row.InterfaceLuid
		if err := windows.GetIfEntry2Ex(level, row); err == nil {
			return nil
		}
		*row = windows.MibIfRow2{InterfaceIndex: index, InterfaceLuid: luid}
	}
	return readBasicInterfaceRow(row)
}

func readBasicInterfaceRow(row *windows.MibIfRow2) error {
	if err := getIfEntry2Proc.Find(); err != nil {
		return err
	}
	status, _, _ := getIfEntry2Proc.Call(uintptr(unsafe.Pointer(row)))
	if status != 0 {
		return windows.Errno(status)
	}
	return nil
}

func readNICCounters(adapter AdapterView) observe.NICCounters {
	index := adapter.IfIndex
	if index == 0 {
		index = adapter.IPv6IfIndex
	}
	guid, err := windows.GUIDFromString(adapter.ID)
	if err != nil || guid == (windows.GUID{}) || index <= 0 {
		return observe.NICCounters{}
	}
	// One interface row covers both address families. Windows can recycle an
	// index after unplugging a device, so verify its identity on each read.
	row := windows.MibIfRow2{InterfaceIndex: uint32(index)}
	if readInterfaceRow(windows.MibIfEntryNormal, &row) != nil ||
		row.InterfaceIndex != uint32(index) || row.InterfaceGuid != guid || row.OperStatus != windows.IfOperStatusUp {
		return observe.NICCounters{}
	}
	return interfaceOctets(&row)
}

func interfaceOctets(row *windows.MibIfRow2) observe.NICCounters {
	c := observe.NICCounters{LUID: row.InterfaceLuid, Received: row.InOctets, Sent: row.OutOctets}
	// Some drivers expose only the per-destination octet counters. Never
	// add them to a populated total or interpret packet counts as bytes.
	if c.Received == 0 {
		c.Received = row.InUcastOctets + row.InMulticastOctets + row.InBroadcastOctets
		c.SplitReceived = c.Received != 0
	}
	if c.Sent == 0 {
		c.Sent = row.OutUcastOctets + row.OutMulticastOctets + row.OutBroadcastOctets
		c.SplitSent = c.Sent != 0
	}
	return c
}
