//go:build !windows

package proxy

import "syscall"

func bindingErrno(errno syscall.Errno) bool       { return errno == syscall.EADDRNOTAVAIL }
func interfaceDownErrno(errno syscall.Errno) bool { return errno == syscall.ENETDOWN }
func isLocalConnectErrno(errno syscall.Errno) bool {
	switch errno {
	// EINVAL is deliberately absent: unlike WSAEINVAL on Windows, Unix connect
	// does not use it to signal a disabled local interface.
	case syscall.EADDRNOTAVAIL,
		syscall.ENETDOWN,
		syscall.ENETUNREACH,
		syscall.ENETRESET,
		syscall.EHOSTDOWN,
		syscall.EHOSTUNREACH:
		return true
	}
	return false
}
