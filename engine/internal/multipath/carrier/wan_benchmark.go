//go:build wanbenchmark

package carrier

import (
	"crypto/tls"
	"errors"
	"net"
	"net/netip"

	"github.com/quic-go/quic-go"
)

// ListenWANBenchmark uses the regular QUIC settings and listener ownership,
// but exposes every UDP payload to the benchmark before it reaches the NIC.
func ListenWANBenchmark(addr netip.AddrPort, identity *tls.Config, wrap WrapSocket) (*Listener, error) {
	if !addr.Addr().Is4() || addr.Addr().IsMulticast() || wrap == nil {
		return nil, errors.New("invalid WAN benchmark listener")
	}
	if identity == nil || identity.ClientAuth != tls.RequireAndVerifyClientCert || identity.ClientCAs == nil || identity.VerifyConnection == nil {
		return nil, errors.New("paired device identity required")
	}
	socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(addr))
	if err != nil {
		return nil, err
	}
	transport := &quic.Transport{Conn: wrap(socket)}
	listener, err := transport.Listen(identity, settings())
	if err != nil {
		_ = transport.Close()
		_ = socket.Close()
		return nil, err
	}
	return &Listener{Listener: listener, transport: transport, socket: socket}, nil
}
