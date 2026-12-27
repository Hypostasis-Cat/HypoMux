// Package netbind contains the Windows socket controls shared by the
// existing proxy dialer and independently bound multipath UDP listeners.
package netbind

import (
	"errors"
	"math/bits"
	"syscall"

	"golang.org/x/sys/windows"
)

const unicastInterface = 31

// Interface sets IP_UNICAST_IF (network byte order) or IPV6_UNICAST_IF
// (host byte order) before the socket is bound to an explicit source.
func Interface(index int, ipv6 bool) func(string, string, syscall.RawConn) error {
	return func(_, _ string, raw syscall.RawConn) error {
		var controlErr error
		err := raw.Control(func(handle uintptr) {
			level, value := windows.IPPROTO_IPV6, index
			if !ipv6 {
				level = windows.IPPROTO_IP
				value = int(bits.ReverseBytes32(uint32(index)))
			}
			controlErr = windows.SetsockoptInt(windows.Handle(handle), level, unicastInterface, value)
		})
		if err != nil {
			return err
		}
		return controlErr
	}
}

// VerifiedIPv4 applies the interface option and reads it back before bind.
// The existing local proxy keeps its original Interface semantics.
func VerifiedIPv4(index int) func(string, string, syscall.RawConn) error {
	set := Interface(index, false)
	return func(network, address string, raw syscall.RawConn) error {
		if err := set(network, address, raw); err != nil {
			return err
		}
		var got int
		var readErr error
		if err := raw.Control(func(fd uintptr) {
			got, readErr = windows.GetsockoptInt(windows.Handle(fd), windows.IPPROTO_IP, unicastInterface)
		}); err != nil {
			return err
		}
		if readErr != nil {
			return readErr
		}
		if got != index && int(bits.ReverseBytes32(uint32(got))) != index {
			return errors.New("socket did not retain the selected IPv4 interface")
		}
		return nil
	}
}
