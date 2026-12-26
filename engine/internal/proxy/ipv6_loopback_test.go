package proxy

import (
	"net"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/testnet"
)

// Check TCP connection establishment and bidirectional UDP I/O independently
// of the proxy. Windows may allow listening on ::1 while blocking connections.
func requireIPv6Loopback(t *testing.T, network string) {
	t.Helper()
	if network == "tcp6" {
		listener, err := net.Listen("tcp6", "[::1]:0")
		if err != nil {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		defer listener.Close()
		dialer := net.Dialer{Timeout: time.Second, LocalAddr: &net.TCPAddr{IP: net.IPv6loopback}}
		client, err := dialer.Dial("tcp6", listener.Addr().String())
		if err != nil {
			t.Skipf("IPv6 loopback connect unavailable: %v", err)
		}
		defer client.Close()
		server, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer server.Close()
		return
	}
	testnet.RequireIPv6UDP(t)
}
