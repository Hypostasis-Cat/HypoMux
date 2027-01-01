//go:build windows

package proxy

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// A missing source affects its binding. Host and route errors require
// comparative evidence; they can be specific to one destination.
func bindingErrno(errno syscall.Errno) bool {
	return errno == windows.WSAEADDRNOTAVAIL
}
func interfaceDownErrno(errno syscall.Errno) bool {
	return errno == windows.WSAENETDOWN || errno == windows.ERROR_NO_NETWORK
}
func isLocalConnectErrno(errno syscall.Errno) bool {
	switch errno {
	// WSAEINVAL is what Windows reports when dialing a socket still pinned to
	// an interface that has just been disabled.
	case windows.WSAEINVAL,
		windows.WSAEADDRNOTAVAIL,
		windows.WSAENETDOWN,
		windows.WSAENETUNREACH,
		windows.WSAENETRESET,
		windows.WSAEHOSTDOWN,
		windows.WSAEHOSTUNREACH:
		return true
	// Win32 codes surface on the same conditions when probing with ICMP.
	case windows.ERROR_INVALID_NETNAME,
		windows.ERROR_NO_NETWORK,
		windows.ERROR_NETWORK_UNREACHABLE,
		windows.ERROR_HOST_UNREACHABLE:
		return true
	}
	return false
}
