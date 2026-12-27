// Package carrier binds one QUIC or TCP/TLS connection to one authorized source.
// It never resolves a hostname, looks up an alternative NIC or falls back
// to an unbound socket if the selected source is no longer usable.
package carrier

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

type Source struct {
	Index int
	IP    netip.Addr
}

var syntheticRange = netip.MustParsePrefix("198.18.0.0/15")

func validSource(s Source) bool {
	if !s.IP.Is4() || s.Index < 0 {
		return false
	}
	if s.IP.IsLoopback() {
		return s.Index == 0
	}
	return s.Index > 0 && s.IP.IsGlobalUnicast() && !syntheticRange.Contains(s.IP)
}

// Both socket types must verify the same interface immediately before use.
func (s Source) bind(cfg *net.ListenConfig) error {
	if !validSource(s) {
		return errors.New("invalid IPv4 source")
	}
	if s.Index != 0 {
		nic, err := net.InterfaceByIndex(s.Index)
		if err != nil {
			return err
		}
		if nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
			return errors.New("selected interface is unavailable")
		}
		addrs, err := nic.Addrs()
		if err != nil {
			return err
		}
		found := false
		for _, a := range addrs {
			if p, e := netip.ParsePrefix(a.String()); e == nil && p.Addr() == s.IP {
				found = true
				break
			}
		}
		if !found {
			return errors.New("source no longer belongs to the selected interface")
		}
		return bindInterface(cfg, nic)
	}
	return nil
}

func (s Source) listen(ctx context.Context) (net.PacketConn, error) {
	var cfg net.ListenConfig
	if err := s.bind(&cfg); err != nil {
		return nil, err
	}
	return cfg.ListenPacket(ctx, "udp4", netip.AddrPortFrom(s.IP, 0).String())
}

func Validate(sources []Source, node netip.AddrPort) error {
	if len(sources) == 0 || len(sources) > wire.MaxPaths || !node.Addr().Is4() ||
		node.Port() == 0 || syntheticRange.Contains(node.Addr()) || !(node.Addr().IsLoopback() || node.Addr().IsGlobalUnicast()) {
		return errors.New("expected an IPv4 node and 1 to 4 paths")
	}
	for i, s := range sources {
		if !validSource(s) || s.IP.IsLoopback() != node.Addr().IsLoopback() {
			return fmt.Errorf("invalid path %d: use an explicit interface and source for a remote node", i)
		}
		for _, prior := range sources[:i] {
			if !s.IP.IsLoopback() && (s.Index == prior.Index || s.IP == prior.IP) {
				return errors.New("duplicate physical path")
			}
		}
	}
	return nil
}

func settings() *quic.Config {
	return &quic.Config{
		Versions:             []quic.Version{quic.Version1},
		EnableDatagrams:      true,
		HandshakeIdleTimeout: 4 * time.Second, MaxIdleTimeout: 15 * time.Second,
		MaxIncomingStreams: 2, MaxIncomingUniStreams: -1,
		InitialStreamReceiveWindow: 512 << 10, MaxStreamReceiveWindow: wire.Window,
		InitialConnectionReceiveWindow: 1 << 20, MaxConnectionReceiveWindow: wire.Window + (256 << 10),
	}
}

// Listener owns its socket and transport. Closing only a quic.Listener
// stops new accepts, but existing connections may retain the UDP port.
type Listener struct {
	*quic.Listener
	transport *quic.Transport
	socket    *net.UDPConn
}

func (l *Listener) Close() error {
	return errors.Join(l.Listener.Close(), l.transport.Close(), l.socket.Close())
}

func Listen(addr netip.AddrPort, identity *tls.Config) (*Listener, error) {
	return ListenWithBudget(addr, identity, nil)
}

func ListenWithBudget(addr netip.AddrPort, identity *tls.Config, budget *SendBudget) (*Listener, error) {
	if !addr.Addr().Is4() || addr.Addr().IsMulticast() {
		return nil, errors.New("invalid IPv4 listen address")
	}
	if identity == nil || identity.ClientAuth != tls.RequireAndVerifyClientCert || identity.ClientCAs == nil || identity.VerifyConnection == nil {
		return nil, errors.New("paired device identity required")
	}
	socket, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(addr))
	if err != nil {
		return nil, err
	}
	transport := &quic.Transport{Conn: socket}
	if budget != nil {
		transport.Conn = &budgetSocket{udpSocket: socket, budget: budget}
	}
	listener, err := transport.Listen(identity, settings())
	if err != nil {
		_ = transport.Close()
		_ = socket.Close()
		return nil, err
	}
	return &Listener{Listener: listener, transport: transport, socket: socket}, nil
}

type Stream interface {
	io.ReadWriter
	SetDeadline(time.Time) error
	SetReadDeadline(time.Time) error
}

type Path struct {
	Index         int
	Generation    uint32
	Conn          *quic.Conn
	Control, Data Stream
	tcp           *tls.Conn
	done          chan struct{}
	rtt           time.Duration
	socket        net.PacketConn
	transport     *quic.Transport
	once          sync.Once
}

// Only benchmark fixtures wrap the UDP socket, e.g. to inject a black hole.
type WrapSocket func(net.PacketConn) net.PacketConn

func Dial(ctx context.Context, src Source, node netip.AddrPort, identity *tls.Config, wrap WrapSocket) (*Path, error) {
	return dialQUIC(ctx, src, node, identity, wrap, settings())
}

// An application UDP mapping can be quiet for longer than the transport
// timeout. The gateway caps its lifetime using actual application activity.
func DialDatagrams(ctx context.Context, src Source, node netip.AddrPort, identity *tls.Config, wrap WrapSocket) (*Path, error) {
	cfg := settings()
	cfg.KeepAlivePeriod = 5 * time.Second
	return dialQUIC(ctx, src, node, identity, wrap, cfg)
}

func dialQUIC(ctx context.Context, src Source, node netip.AddrPort, identity *tls.Config, wrap WrapSocket, cfg *quic.Config) (*Path, error) {
	if err := Validate([]Source{src}, node); err != nil {
		return nil, err
	}
	if identity == nil || identity.InsecureSkipVerify || identity.RootCAs == nil || identity.VerifyConnection == nil {
		return nil, errors.New("paired node identity required")
	}
	socket, err := src.listen(ctx)
	if err != nil {
		return nil, err
	}
	if wrap != nil {
		socket = wrap(socket)
	}
	transport := &quic.Transport{Conn: socket}
	q, err := transport.Dial(ctx, net.UDPAddrFromAddrPort(node), identity, cfg)
	if err != nil {
		_ = socket.Close()
		_ = transport.Close()
		return nil, err
	}
	p := &Path{Conn: q, socket: socket, transport: transport}
	if p.Control, err = q.OpenStreamSync(ctx); err == nil {
		p.Data, err = q.OpenStreamSync(ctx)
	}
	if err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

func (p *Path) Close() { p.close(0) }

func (p *Path) Abort() { p.close(quic.ApplicationErrorCode(wire.Reset)) }

func IsReset(err error) bool {
	var a *quic.ApplicationError
	return errors.As(err, &a) && a.ErrorCode == quic.ApplicationErrorCode(wire.Reset)
}

func (p *Path) close(code quic.ApplicationErrorCode) {
	p.once.Do(func() {
		if p.tcp != nil {
			close(p.done)
			// Avoid blocking on TLS close_notify behind a stalled writer.
			_ = p.tcp.NetConn().Close()
			return
		}
		_ = p.Conn.CloseWithError(code, "")
		if p.socket != nil {
			_ = p.socket.Close()
			_ = p.transport.Close()
		}
	})
}

func (p *Path) Done() <-chan struct{} {
	if p.tcp != nil {
		return p.done
	}
	return p.Conn.Context().Done()
}

func (p *Path) TCP() bool { return p.tcp != nil }

func (p *Path) Stats() quic.ConnectionStats {
	if p.tcp != nil {
		// The TCP handshake gives a conservative initial RTT. Never
		// count TCP bytes as QUIC payload or invent packet loss stats.
		return quic.ConnectionStats{MinRTT: p.rtt, SmoothedRTT: p.rtt}
	}
	return p.Conn.ConnectionStats()
}

func (p *Path) Deadline(t time.Time) error {
	if err := p.Control.SetDeadline(t); err != nil {
		return err
	}
	if p.Data != nil {
		return p.Data.SetDeadline(t)
	}
	return nil
}
