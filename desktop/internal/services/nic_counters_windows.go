//go:build windows

package services

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"golang.org/x/sys/windows"
)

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
	if windows.GetIfEntry2Ex(windows.MibIfEntryNormal, &row) != nil ||
		row.InterfaceGuid != guid || row.OperStatus != windows.IfOperStatusUp {
		return observe.NICCounters{}
	}
	return observe.NICCounters{LUID: row.InterfaceLuid, Received: row.InOctets, Sent: row.OutOctets}
}
