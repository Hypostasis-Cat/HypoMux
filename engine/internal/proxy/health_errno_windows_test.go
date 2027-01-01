//go:build windows

package proxy

import (
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsPathErrorScope(t *testing.T) {
	srv, a, _ := testAdmissionServer(t)
	h := srv.health
	for _, errno := range []syscall.Errno{windows.WSAEINVAL, windows.WSAEHOSTUNREACH, windows.WSAENETUNREACH, windows.WSAENETRESET} {
		if h.localError(a, "tcp6", errno) {
			t.Errorf("ambiguous error %d disabled path", errno)
		}
	}
	for range 32 {
		h.localError(a, "tcp6", windows.WSAEADDRNOTAVAIL)
	}
	if v := h.familySnapshot(a, "tcp6"); v.ConsecutiveFailures != 1 || h.familyAvailable(a, "udp6") || !h.familyAvailable(a, "tcp4") {
		t.Fatalf("source error=%+v", v)
	}
	for range 4 {
		h.localError(a, "tcp4", windows.WSAENETDOWN)
	}
	adapters, _ := h.snapshot()
	if adapters[a.Name].ConsecutiveFailures != 1 || adapters[a.Name].State != "cooldown" {
		t.Fatalf("down link=%+v", adapters[a.Name])
	}
	if via, ok := srv.scheduler.Select(nil); !ok || via.Name == "a" {
		t.Fatal("confirmed interface failure failed to divert")
	}
}

func TestLocalConnectErrnoClassifiesWindowsCodes(t *testing.T) {
	local := map[string]syscall.Errno{
		"WSAEINVAL":                 windows.WSAEINVAL,
		"WSAEADDRNOTAVAIL":          windows.WSAEADDRNOTAVAIL,
		"WSAENETDOWN":               windows.WSAENETDOWN,
		"WSAENETUNREACH":            windows.WSAENETUNREACH,
		"WSAENETRESET":              windows.WSAENETRESET,
		"WSAEHOSTDOWN":              windows.WSAEHOSTDOWN,
		"WSAEHOSTUNREACH":           windows.WSAEHOSTUNREACH,
		"ERROR_INVALID_NETNAME":     windows.ERROR_INVALID_NETNAME,
		"ERROR_NO_NETWORK":          windows.ERROR_NO_NETWORK,
		"ERROR_NETWORK_UNREACHABLE": windows.ERROR_NETWORK_UNREACHABLE,
		"ERROR_HOST_UNREACHABLE":    windows.ERROR_HOST_UNREACHABLE,
	}
	for name, errno := range local {
		if !isLocalConnectErrno(errno) {
			t.Errorf("%s (%d) was not classified as a local failure", name, uintptr(errno))
		}
	}
	remote := map[string]syscall.Errno{
		"WSAECONNREFUSED": windows.WSAECONNREFUSED,
		"WSAECONNRESET":   windows.WSAECONNRESET,
		"WSAECONNABORTED": windows.WSAECONNABORTED,
		"WSAETIMEDOUT":    windows.WSAETIMEDOUT,
	}
	for name, errno := range remote {
		if isLocalConnectErrno(errno) {
			t.Errorf("%s (%d) was classified as a local failure", name, uintptr(errno))
		}
	}
}
