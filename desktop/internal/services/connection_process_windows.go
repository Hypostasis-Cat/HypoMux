//go:build windows

package services

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"unsafe"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/processes"
	"golang.org/x/sys/windows"
)

const tcpTableOwnerPIDAll = 5

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

type tcpRowOwnerPID struct {
	State      uint32
	LocalAddr  uint32
	LocalPort  uint32
	RemoteAddr uint32
	RemotePort uint32
	OwningPID  uint32
}

type tcpEndpointPair struct {
	local  uint16
	remote uint16
}

func resolveConnectionProcesses(connections []connectionTelemetry) map[uint64]string {
	wanted := make(map[tcpEndpointPair][]uint64, len(connections))
	for _, item := range connections {
		_, clientPortValue, clientErr := net.SplitHostPort(item.Client)
		_, listenerPortValue, listenerErr := net.SplitHostPort(item.Listener)
		if clientErr != nil || listenerErr != nil {
			continue
		}
		var clientPort, listenerPort uint16
		if _, err := fmt.Sscan(clientPortValue, &clientPort); err != nil {
			continue
		}
		if _, err := fmt.Sscan(listenerPortValue, &listenerPort); err != nil {
			continue
		}
		key := tcpEndpointPair{local: clientPort, remote: listenerPort}
		wanted[key] = append(wanted[key], item.ID)
	}
	if len(wanted) == 0 {
		return map[uint64]string{}
	}

	result := make(map[uint64]string)
	processCache := make(map[uint32]string)
	for _, row := range tcpOwnerRows() {
		key := tcpEndpointPair{
			local:  networkPort(row.LocalPort),
			remote: networkPort(row.RemotePort),
		}
		ids := wanted[key]
		if len(ids) == 0 {
			continue
		}
		name, exists := processCache[row.OwningPID]
		if !exists {
			name = processes.ImageName(row.OwningPID)
			processCache[row.OwningPID] = name
		}
		for _, id := range ids {
			result[id] = name
		}
	}
	return result
}

func tcpOwnerRows() []tcpRowOwnerPID {
	return tcpRows[tcpRowOwnerPID](windows.AF_INET)
}

type tcp6RowOwnerPID struct {
	LocalAddr                                 [16]byte
	LocalScope, LocalPort                     uint32
	RemoteAddr                                [16]byte
	RemoteScope, RemotePort, State, OwningPID uint32
}

// Prefer an exact listener. Wildcard listeners also accept loopback clients.
func proxyListenerName(addr netip.AddrPort) string {
	var wildcard, exact uint32
	record := func(ip netip.Addr, port, state, pid uint32) {
		if state != 2 || networkPort(port) != addr.Port() {
			return
		}
		if ip == addr.Addr() {
			exact = pid
		} else if ip.IsUnspecified() {
			wildcard = pid
		}
	}
	if addr.Addr().Is4() {
		for _, row := range tcpOwnerRows() {
			var ip [4]byte
			binary.LittleEndian.PutUint32(ip[:], row.LocalAddr)
			record(netip.AddrFrom4(ip), row.LocalPort, row.State, row.OwningPID)
		}
	}
	if exact == 0 && wildcard == 0 {
		for _, row := range tcpRows[tcp6RowOwnerPID](windows.AF_INET6) {
			record(netip.AddrFrom16(row.LocalAddr).Unmap(), row.LocalPort, row.State, row.OwningPID)
		}
	}
	if exact == 0 {
		exact = wildcard
	}
	if exact == 0 {
		return ""
	}
	if path := processes.ImageName(exact); path != "" {
		return filepath.Base(path)
	}
	// A service account can deny PROCESS_QUERY_LIMITED_INFORMATION.
	// The TCP owner PID can still be resolved from the process snapshot.
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == exact {
			return filepath.Base(windows.UTF16ToString(entry.ExeFile[:]))
		}
	}
	return ""
}

func tcpRows[T tcpRowOwnerPID | tcp6RowOwnerPID](family uintptr) []T {
	size := uint32(0)
	status, _, _ := getExtendedTCPTable.Call(
		0, uintptr(unsafe.Pointer(&size)), 0, family, uintptr(tcpTableOwnerPIDAll), 0,
	)
	if status != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size < 4 {
		return nil
	}
	buffer := make([]byte, size)
	status, _, _ = getExtendedTCPTable.Call(
		uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)), 0,
		family, uintptr(tcpTableOwnerPIDAll), 0,
	)
	if status != 0 {
		return nil
	}
	count := *(*uint32)(unsafe.Pointer(&buffer[0]))
	var row T
	rowSize := unsafe.Sizeof(row)
	if uintptr(4)+uintptr(count)*rowSize > uintptr(len(buffer)) {
		return nil
	}
	rows := make([]T, 0, count)
	for index := uint32(0); index < count; index++ {
		rowOffset := 4 + int(index)*int(rowSize)
		rows = append(rows, *(*T)(unsafe.Pointer(&buffer[rowOffset])))
	}
	return rows
}

func networkPort(value uint32) uint16 {
	port := uint16(value)
	return port<<8 | port>>8
}
