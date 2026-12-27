// Package testnet checks host networking prerequisites for integration tests.
package testnet

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"testing"
	"time"
)

// RequireIPv6UDP verifies both directions on the host before exercising a
// product path. A successful listen alone does not establish UDP reachability.
func RequireIPv6UDP(t *testing.T) {
	t.Helper()
	if err := probeIPv6UDP(); err != nil {
		if os.Getenv("HYPOMUX_REQUIRE_IPV6_UDP_LOOPBACK") == "1" {
			t.Fatalf("required host IPv6 UDP loopback unavailable: %v", err)
		}
		t.Skipf("host IPv6 UDP loopback unavailable: %v", err)
	}
}

func probeIPv6UDP() error {
	server, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback})
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer server.Close()
	client, err := net.DialUDP("udp6", &net.UDPAddr{IP: net.IPv6loopback}, server.LocalAddr().(*net.UDPAddr))
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer client.Close()

	deadline := time.Now().Add(time.Second)
	if err = client.SetDeadline(deadline); err != nil {
		return err
	}
	if err = server.SetDeadline(deadline); err != nil {
		return err
	}
	payload, buffer := []byte{1}, make([]byte, 2)
	if _, err = client.Write(payload); err != nil {
		return fmt.Errorf("send: %w", err)
	}
	n, peer, err := server.ReadFromUDP(buffer)
	if err != nil {
		return fmt.Errorf("receive: %w", err)
	}
	if _, err = server.WriteToUDP(buffer[:n], peer); err != nil {
		return fmt.Errorf("send reply: %w", err)
	}
	n, err = client.Read(buffer)
	if err != nil {
		return fmt.Errorf("receive reply: %w", err)
	}
	if !bytes.Equal(buffer[:n], payload) {
		return fmt.Errorf("reply payload mismatch")
	}
	return nil
}
