//go:build linux && !android

package relay

import (
	"net"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func checkEgressInterface(t *testing.T, raw syscall.RawConn, want net.Interface) {
	t.Helper()
	var got string
	var readErr error
	if err := raw.Control(func(fd uintptr) {
		got, readErr = unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
	}); err != nil {
		t.Fatal(err)
	}
	if readErr != nil || got != want.Name {
		t.Fatalf("socket interface = %q, want %q, err=%v", got, want.Name, readErr)
	}
}
