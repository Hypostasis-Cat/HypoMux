package carrier

import (
	"errors"
	"net"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func bindInterface(lc *net.ListenConfig, nic *net.Interface) error {
	if nic.Flags&net.FlagPointToPoint != 0 || len(nic.HardwareAddr) == 0 {
		return errors.New("expected a link-layer network interface")
	}
	lc.Control = func(_, _ string, raw syscall.RawConn) error {
		var bindErr error
		if err := raw.Control(func(fd uintptr) {
			bindErr = unix.BindToDevice(int(fd), nic.Name)
			if bindErr != nil {
				return
			}
			var got string
			got, bindErr = unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
			if bindErr == nil && strings.TrimRight(got, "\x00") != nic.Name {
				bindErr = errors.New("socket device binding mismatch")
			}
		}); err != nil {
			return err
		}
		return bindErr
	}
	return nil
}
