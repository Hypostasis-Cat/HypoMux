package services

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/common/varbin"
	httpProxy "github.com/sagernet/sing/protocol/http"
	"github.com/sagernet/sing/protocol/socks"
	"github.com/sagernet/sing/protocol/socks/socks5"
)

// The checker and the live relay use the same client. A transport is
// either the configured interface, Core SOCKS channel, or local loopback.
type upstreamClient struct {
	spec     routing.ProxySpec
	password string
	tcp, udp N.Dialer
}

var (
	errProxyAuth    = errors.New("proxy authentication failed")
	errProxyRefused = errors.New("proxy request refused")
	errProxyRelay   = errors.New("unusable UDP relay")
)

func (p upstreamClient) server() M.Socksaddr {
	return M.ParseSocksaddrHostPort(p.spec.Address, uint16(p.spec.Port))
}

func (p upstreamClient) connect(ctx context.Context, dst M.Socksaddr) (net.Conn, error) {
	if p.spec.Protocol == "http" {
		client := httpProxy.NewClient(httpProxy.Options{Dialer: p.tcp, Server: p.server(), Username: p.spec.Username, Password: p.password})
		c, err := client.DialContext(ctx, "tcp", dst)
		if err != nil && err.Error() == "authentication required" {
			return nil, errProxyAuth
		}
		return c, err
	}
	c, _, err := p.socksRequest(ctx, p.tcp, socks5.CommandConnect, dst)
	return c, err
}

func (p upstreamClient) socksRequest(ctx context.Context, via N.Dialer, cmd byte, dst M.Socksaddr) (net.Conn, M.Socksaddr, error) {
	c, err := via.DialContext(ctx, "tcp", p.server())
	if err != nil {
		return nil, M.Socksaddr{}, err
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	reply, err := p.handshake(c, cmd, dst)
	if !stop() {
		err = ctx.Err()
	}
	if err != nil {
		c.Close()
		return nil, M.Socksaddr{}, err
	}
	return c, reply.Bind.Unwrap(), nil
}

// Require the exact advertised method. In particular, a server choosing
// anonymous access cannot validate a username/password probe.
func (p upstreamClient) handshake(c net.Conn, cmd byte, dst M.Socksaddr) (socks5.Response, error) {
	method := byte(socks5.AuthTypeNotRequired)
	if p.spec.Username != "" {
		method = socks5.AuthTypeUsernamePassword
	}
	if err := socks5.WriteAuthRequest(c, socks5.AuthRequest{Methods: []byte{method}}); err != nil {
		return socks5.Response{}, err
	}
	r := varbin.StubReader(c)
	answer, err := socks5.ReadAuthResponse(r)
	if err != nil {
		return socks5.Response{}, err
	}
	if answer.Method != method {
		return socks5.Response{}, errProxyAuth
	}
	if method == socks5.AuthTypeUsernamePassword {
		err = socks5.WriteUsernamePasswordAuthRequest(c, socks5.UsernamePasswordAuthRequest{Username: p.spec.Username, Password: p.password})
		if err != nil {
			return socks5.Response{}, err
		}
		auth, err := socks5.ReadUsernamePasswordAuthResponse(r)
		if err != nil {
			return socks5.Response{}, err
		}
		if auth.Status != socks5.UsernamePasswordStatusSuccess {
			return socks5.Response{}, errProxyAuth
		}
	}
	if err = socks5.WriteRequest(c, socks5.Request{Command: cmd, Destination: dst}); err != nil {
		return socks5.Response{}, err
	}
	reply, err := socks5.ReadResponse(r)
	if reply.ReplyCode != 0 {
		return socks5.Response{}, errProxyRefused
	}
	return reply, err
}

// Keep the control stream alive for exactly the lifetime of the datagram
// connection. The upstream supplies the relay port, not the destination.
func (p upstreamClient) associate(ctx context.Context) (net.Conn, net.Conn, error) {
	if !p.spec.ForwardUDP() {
		return nil, nil, errProxyRefused
	}
	unspecified := netip.IPv4Unspecified()
	if p.server().IsIPv6() {
		unspecified = netip.IPv6Unspecified()
	}
	control, relay, err := p.socksRequest(ctx, p.udp, socks5.CommandUDPAssociate, M.Socksaddr{Addr: unspecified})
	if err != nil {
		return nil, nil, err
	}
	server := p.server()
	if relay.Addr.IsUnspecified() {
		relay.Addr = server.Addr
	}
	// A proxy may use a separate LAN relay, but never redirect the
	// diagnostic probe to a public host or cross the loopback boundary.
	if _, e := routing.ProxyAddress(relay.Addr.String(), int(relay.Port)); e != nil || relay.Addr.IsLoopback() != server.Addr.IsLoopback() {
		control.Close()
		return nil, nil, errProxyRelay
	}
	data, err := p.udp.DialContext(ctx, "udp", relay)
	if err != nil {
		control.Close()
		return nil, nil, err
	}
	// Never let ReadFrom change the destination of the next write on
	// the outer SOCKS connection when using a nested LAN detour.
	if outer, ok := data.(*socks.AssociatePacketConn); ok {
		data = fixedRelay{outer, relay.UDPAddr()}
	}
	return control, data, nil
}

type fixedRelay struct {
	*socks.AssociatePacketConn
	peer *net.UDPAddr
}

func (r fixedRelay) Write(b []byte) (int, error) {
	_, err := r.WriteTo(b, r.peer)
	if err != nil {
		return 0, err
	}
	return len(b), nil
}

// Limit the client-facing socket to SOCKS5 with per-session credentials.
// The caller never logs credentials or peer-controlled protocol errors.
func upstreamHandshake(c net.Conn, password string) (string, socks5.Request, error) {
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	r := varbin.StubReader(c)
	methods, err := socks5.ReadAuthRequest(r)
	if err != nil || len(methods.Methods) != 1 || methods.Methods[0] != socks5.AuthTypeUsernamePassword {
		return "", socks5.Request{}, errProxyAuth
	}
	if err = socks5.WriteAuthResponse(c, socks5.AuthResponse{Method: socks5.AuthTypeUsernamePassword}); err != nil {
		return "", socks5.Request{}, err
	}
	auth, err := socks5.ReadUsernamePasswordAuthRequest(r)
	if err != nil || auth.Password != password {
		_ = socks5.WriteUsernamePasswordAuthResponse(c, socks5.UsernamePasswordAuthResponse{Status: 1})
		return "", socks5.Request{}, errProxyAuth
	}
	if err = socks5.WriteUsernamePasswordAuthResponse(c, socks5.UsernamePasswordAuthResponse{}); err != nil {
		return "", socks5.Request{}, err
	}
	request, err := socks5.ReadRequest(r)
	return auth.Username, request, err
}
