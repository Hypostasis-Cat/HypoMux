//go:build switchlabtest

package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
)

// ListenSwitchLab is a test-only v3 relay. A literal service label is
// translated to the two fixed loopback responders before any egress dial.
// The helper never opens a wildcard listener or forwards a supplied address.
func ListenSwitchLab(id *tls.Config, bind, tcp, udp netip.AddrPort, transport string) (*Server, error) {
	loop := netip.MustParseAddr("127.0.0.1")
	label := netip.MustParseAddrPort("1.1.1.1:443")
	if bind.Addr() != loop || tcp.Addr() != loop || udp.Addr() != loop || tcp.Port() < 1024 || udp.Port() < 1024 ||
		(transport != carrier.TCP && transport != carrier.QUIC) {
		return nil, errors.New("expected fixed loopback targets")
	}
	s, err := Listen(Config{Listen: bind, Identity: id, Dynamic: true, DualStack: true, PublicIP: netip.MustParseAddr("9.9.9.9"),
		Transport: transport, Lifetime: 45 * time.Second, MaxSessions: 4})
	if err != nil {
		return nil, err
	}
	s.dialTCP = func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp4" || address != label.String() {
			return nil, errors.New("unexpected test label")
		}
		return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "tcp4", tcp.String())
	}
	s.listenUDP = func() (net.PacketConn, error) {
		c, err := net.DialUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(loop, 0)), net.UDPAddrFromAddrPort(udp))
		if err != nil {
			return nil, err
		}
		return switchLabUDP{c, label}, nil
	}
	s.listenUDP6 = func() (net.PacketConn, error) { return nil, errors.New("no IPv6 test label") }
	return s, nil
}

type switchLabUDP struct {
	*net.UDPConn
	label netip.AddrPort
}

func (c switchLabUDP) WriteTo(b []byte, addr net.Addr) (int, error) {
	a, ok := addr.(*net.UDPAddr)
	if !ok || a.AddrPort() != c.label {
		return 0, errors.New("unexpected UDP test label")
	}
	return c.Write(b)
}

func (c switchLabUDP) ReadFrom(b []byte) (int, net.Addr, error) {
	n, err := c.Read(b)
	return n, net.UDPAddrFromAddrPort(c.label), err
}
