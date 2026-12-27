package carrier

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

const (
	QUIC = "quic"
	TCP  = "tcp"
	Auto = "auto"
)

func ValidTransport(transport string) bool {
	return transport == "" || transport == QUIC || transport == TCP || transport == Auto
}

// ListenTCP validates the pairing policy before exposing a socket. Handshakes
// run in the relay's bounded accept pool, never on the listener goroutine.
func ListenTCP(addr netip.AddrPort, identity *tls.Config) (net.Listener, error) {
	if !addr.Addr().Is4() || addr.Addr().IsMulticast() {
		return nil, errors.New("invalid IPv4 listen address")
	}
	if identity == nil || identity.ClientAuth != tls.RequireAndVerifyClientCert || identity.ClientCAs == nil || identity.VerifyConnection == nil {
		return nil, errors.New("paired device identity required")
	}
	socket, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		return nil, err
	}
	cfg := identity.Clone()
	cfg.MinVersion = tls.VersionTLS13
	cfg.SessionTicketsDisabled = true
	return tls.NewListener(socket, cfg), nil
}

// TCP uses the same authenticated frame format as QUIC. The two directions
// share one TLS connection. Each wire frame is written with one atomic Write,
// and exactly one reader dispatches the two kinds after READY.
func NewTCPPath(ctx context.Context, conn *tls.Conn) (*Path, error) {
	start := time.Now()
	if err := conn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	cs := conn.ConnectionState()
	if cs.Version != tls.VersionTLS13 || cs.NegotiatedProtocol != wire.ALPN || cs.DidResume ||
		len(cs.VerifiedChains) == 0 || len(cs.PeerCertificates) != 1 {
		return nil, errors.New("expected paired TLS 1.3 peer")
	}
	return &Path{tcp: conn, Control: conn, Data: conn, done: make(chan struct{}), rtt: time.Since(start)}, nil
}

func DialTCP(ctx context.Context, src Source, node netip.AddrPort, identity *tls.Config) (*Path, error) {
	if err := Validate([]Source{src}, node); err != nil {
		return nil, err
	}
	if identity == nil || identity.InsecureSkipVerify || identity.RootCAs == nil || identity.VerifyConnection == nil {
		return nil, errors.New("paired node identity required")
	}
	var binding net.ListenConfig
	if err := src.bind(&binding); err != nil {
		return nil, err
	}
	d := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(src.IP, 0)), Control: binding.Control}
	raw, err := d.DialContext(ctx, "tcp4", node.String())
	if err != nil {
		return nil, err
	}
	if raw.LocalAddr().(*net.TCPAddr).AddrPort().Addr() != src.IP {
		raw.Close()
		return nil, errors.New("TCP local address changed")
	}
	cfg := identity.Clone()
	cfg.MinVersion = tls.VersionTLS13
	cfg.ClientSessionCache = nil
	p, err := NewTCPPath(ctx, tls.Client(raw, cfg))
	if err != nil {
		raw.Close()
	}
	return p, err
}
