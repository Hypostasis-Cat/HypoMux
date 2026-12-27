//go:build windows || (linux && !android)

package relay

import (
	"net"
	"syscall"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
)

// Read socket options on loopback. Only the two IPv6 egress sockets should
// have a selected interface. All listeners and connections stay local.
func TestGatewayEgress6Interface(t *testing.T) {
	nics, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	var loop net.Interface
	for _, nic := range nics {
		if nic.Flags&net.FlagLoopback != 0 && nic.Flags&net.FlagUp != 0 {
			loop = nic
			break
		}
	}
	if loop.Index == 0 {
		t.Fatal("missing loopback interface")
	}
	_, server := gatewayTestIdentities(t)
	s, err := Listen(Config{Listen: udpLoop, Transport: carrier.TCP, Identity: server, PublicIP: udpNode,
		Dynamic: true, DualStack: true, Egress6Interface: loop.Name})
	if err != nil {
		t.Fatal(err)
	}
	defer s.tcp.Close()
	for _, tc := range []struct {
		network string
		address string
		listen  func() (net.PacketConn, error)
		want    net.Interface
	}{
		{"tcp4", "127.0.0.1:0", s.listenUDP, net.Interface{}},
		{"tcp6", "[::1]:0", s.listenUDP6, loop},
	} {
		t.Run(tc.network, func(t *testing.T) {
			origin, err := net.Listen(tc.network, tc.address)
			if err != nil {
				t.Fatal(err)
			}
			defer origin.Close()
			tcp, err := s.dialTCP(t.Context(), tc.network, origin.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer tcp.Close()
			udp, err := tc.listen()
			if err != nil {
				t.Fatal(err)
			}
			defer udp.Close()
			for _, socket := range []syscall.Conn{tcp.(*net.TCPConn), udp.(*net.UDPConn)} {
				raw, err := socket.SyscallConn()
				if err != nil {
					t.Fatal(err)
				}
				checkEgressInterface(t, raw, tc.want)
			}
		})
	}
}
