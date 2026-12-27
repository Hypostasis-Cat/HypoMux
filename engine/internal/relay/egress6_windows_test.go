package relay

import (
	"net"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func checkEgressInterface(t *testing.T, raw syscall.RawConn, want net.Interface) {
	t.Helper()
	level := windows.IPPROTO_IP
	if want.Index != 0 {
		level = windows.IPPROTO_IPV6
	}
	var got int
	var readErr error
	if err := raw.Control(func(fd uintptr) {
		const unicastInterface = 31
		got, readErr = windows.GetsockoptInt(windows.Handle(fd), level, unicastInterface)
	}); err != nil {
		t.Fatal(err)
	}
	if readErr != nil || got != want.Index {
		t.Fatalf("socket interface = %d, want %d, err=%v", got, want.Index, readErr)
	}
}
