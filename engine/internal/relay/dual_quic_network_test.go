//go:build windows && multipathintegration

package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
	"github.com/quic-go/quic-go"
)

// Expose only the encapsulated destination to quic-go. The underlying
// connected socket can send only to the loopback SOCKS UDP listener.
type socksTestPackets struct {
	udpTestSocket
	peer   netip.AddrPort
	header []byte
}

type udpTestSocket interface {
	net.Conn
	SetReadBuffer(int) error
	SetWriteBuffer(int) error
}

func (p *socksTestPackets) WriteTo(data []byte, to net.Addr) (int, error) {
	if to.String() != p.peer.String() {
		return 0, errors.New("unexpected QUIC destination")
	}
	if _, err := p.Write(udpRequest(p.peer, data)); err != nil {
		return 0, err
	}
	return len(data), nil
}

func (p *socksTestPackets) ReadFrom(b []byte) (int, net.Addr, error) {
	buf := make([]byte, len(b)+len(p.header))
	n, err := p.Read(buf)
	if err != nil {
		return 0, nil, err
	}
	if !bytes.HasPrefix(buf[:n], p.header) {
		return 0, nil, errors.New("unexpected SOCKS UDP response")
	}
	return copy(b, buf[len(p.header):n]), net.UDPAddrFromAddrPort(p.peer), nil
}

// A real, certificate-verified QUIC handshake over a v3 UDP association.
// Both carrier paths stay on loopback. Only the IPv6 gateway egress goes
// to the Internet. No HTTP objects or benchmark payloads are requested.
func TestDualGatewayPublicQUIC6(t *testing.T) {
	if os.Getenv("HYPOMUX_GATEWAY_PUBLIC_QUIC6") != "1" {
		t.Skip("opt in to an Internet QUIC handshake")
	}
	host := os.Getenv("HYPOMUX_GATEWAY_TLS_HOST")
	if host == "" {
		host = "www.cloudflare.com"
	}
	dst := gatewayTLSTarget(t, udpNode, host, "6")
	client, node := gatewayTestIdentities(t)
	proxy, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(udpLoop))
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	name := os.Getenv("HYPOMUX_GATEWAY_EGRESS6_INTERFACE")
	s, err := Listen(Config{Listen: udpLoop, Identity: node, Dynamic: true, DualStack: true, PublicIP: udpNode, Egress6Interface: name})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	f := &udpFixture{proxy: proxy, auth: remoteclient.NewCredentials(), live: new(flow.Monitor)}
	gateway := remoteclient.Exit{Node: s.Addr(), Public: true, DualStack: true, Identity: client, Options: flow.Options{Live: f.live},
		Sources:    []carrier.Source{{IP: udpLoop.Addr()}, {IP: udpLoop.Addr()}},
		Transports: []string{remoteclient.Split, remoteclient.Split}}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		if c, err := proxy.AcceptTCP(); err == nil {
			_, _ = gateway.ServeSOCKS(ctx, c, f.auth)
		}
	}()
	defer func() {
		cancel()
		proxy.Close()
		<-stopped
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	ctrl, sock := associate(t, proxy.Addr().String(), f.auth, dst)
	defer ctrl.Close()
	if sock == nil {
		t.Fatal("SOCKS UDP association refused")
	}
	waitUDPPath(t, f, 0, "active")
	waitUDPPath(t, f, 1, "active")
	if err := sock.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	tp := &quic.Transport{Conn: &socksTestPackets{udpTestSocket: sock, peer: dst, header: udpRequest(dst, nil)}}
	defer tp.Close()
	c, err := tp.Dial(ctx, net.UDPAddrFromAddrPort(dst), &tls.Config{ServerName: host, NextProtos: []string{"h3"}, MinVersion: tls.VersionTLS13}, &quic.Config{HandshakeIdleTimeout: 6 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseWithError(0, "")
	state := c.ConnectionState().TLS
	if state.NegotiatedProtocol != "h3" || len(state.VerifiedChains) == 0 {
		t.Fatal("expected verified h3")
	}
	t.Logf("QUIC over bonded SOCKS UDP: IPv6 egress=%q peer=%s verified=%s", name, host, state.NegotiatedProtocol)
}
