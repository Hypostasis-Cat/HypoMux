//go:build windows || (linux && !android)

package relay

import (
	"context"
	"errors"
	"net"
	"syscall"
)

type socketControl func(string, string, syscall.RawConn) error

// Install controls only on outbound IPv6 sockets. The tunnel listener and
// IPv4 forwarding retain their original route regardless of this setting.
func (s *Server) configureEgress6(name string, dialer *net.Dialer) error {
	nic, err := net.InterfaceByName(name)
	if err != nil {
		return err
	}
	if nic.Flags&net.FlagUp == 0 {
		return errors.New("interface is down")
	}
	control, err := egress6Control(nic)
	if err != nil {
		return err
	}
	dialer.Control = func(network, address string, raw syscall.RawConn) error {
		if network == "tcp6" {
			return control(network, address, raw)
		}
		return nil
	}
	s.listenUDP6 = func() (net.PacketConn, error) {
		lc := net.ListenConfig{Control: control}
		return lc.ListenPacket(context.Background(), "udp6", "[::]:0")
	}
	// Check socket permissions before reporting readiness. No traffic is
	// sent, and a failure never retries on the system route.
	test, err := s.listenUDP6()
	if err != nil {
		return err
	}
	return test.Close()
}
