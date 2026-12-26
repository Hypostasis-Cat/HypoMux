//go:build windows

package services

import (
	"net"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func routeListenConfig() net.ListenConfig {
	return net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		const exclusiveAddrUse = ^windows.SO_REUSEADDR
		var setErr error
		err := raw.Control(func(fd uintptr) {
			setErr = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, exclusiveAddrUse, 1)
		})
		if err != nil {
			return err
		}
		return setErr
	}}
}

func ownsRouteConnection(c *net.TCPConn, pid uint32) bool {
	const loopback = 0x0100007f // IPv4 in the Windows TCP table
	const established = 5
	agent := c.LocalAddr().(*net.TCPAddr).AddrPort()
	worker := c.RemoteAddr().(*net.TCPAddr).AddrPort()
	// The table can grow between the required-size query and the read.
	// Retry a missing row briefly, never a mismatched owner.
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(5 * time.Millisecond)
		}
		for _, row := range tcpOwnerRows() {
			if row.State == established && row.LocalAddr == loopback && row.RemoteAddr == loopback &&
				networkPort(row.LocalPort) == worker.Port() && networkPort(row.RemotePort) == agent.Port() {
				return row.OwningPID == pid && pid != 0
			}
		}
	}
	return false
}
