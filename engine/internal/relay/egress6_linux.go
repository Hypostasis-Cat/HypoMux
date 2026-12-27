//go:build linux && !android

package relay

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

func egress6Control(nic *net.Interface) (socketControl, error) {
	return func(_, _ string, raw syscall.RawConn) error {
		var bindErr error
		if err := raw.Control(func(fd uintptr) {
			bindErr = unix.BindToDevice(int(fd), nic.Name)
		}); err != nil {
			return err
		}
		return bindErr
	}, nil
}
