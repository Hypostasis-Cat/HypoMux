package services

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/protocol/socks"
	"golang.org/x/net/quic"
)

// Explicit opt-in only. Exercise a known proxy without changing TUN,
// Windows proxy settings, the routing table or a stored profile.
func TestRealProxyProbe(t *testing.T) {
	address := os.Getenv("HYPOMUX_TEST_UPSTREAM")
	if address == "" {
		t.Skip("set HYPOMUX_TEST_UPSTREAM to a known local or LAN proxy IP:port")
	}
	ep, err := netip.ParseAddrPort(address)
	if err != nil {
		t.Fatal(err)
	}
	for _, protocol := range []string{"socks5", "http"} {
		t.Run(protocol, func(t *testing.T) {
			p := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("a", 24), Name: "test", Protocol: protocol, Address: ep.Addr().String(), Port: int(ep.Port())}}
			result, err := ProbeProxy(t.Context(), p)
			t.Logf("proxy results %+v", result)
			if err != nil || result.Port.Status != "ok" || result.TCP.Status != "ok" || protocol == "socks5" && result.UDP.Status != "ok" {
				t.Fatal("real proxy probe failed", err)
			}
		})
	}
}

// A successful handshake and bidirectional stream through the local
// session relay and the installed SOCKS5 server. No TUN is started.
// Only run this with a known local proxy that permits loopback targets.
func TestRealProxyQUIC(t *testing.T) {
	address := os.Getenv("HYPOMUX_TEST_LOOPBACK_SOCKS5")
	if address == "" {
		t.Skip("set HYPOMUX_TEST_LOOPBACK_SOCKS5 to explicitly test a local server")
	}
	ep, err := netip.ParseAddrPort(address)
	if err != nil || !ep.Addr().IsLoopback() {
		t.Fatal("expected a loopback SOCKS address")
	}
	p := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("a", 24), Name: "real", Protocol: "socks5", Address: ep.Addr().String(), Port: int(ep.Port())}}
	t.Log("listener process", proxyListenerName(ep))
	hot, _ := testHotClient(t, p)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cert := httptest.NewTLSServer(nil)
	defer cert.Close()
	roots := x509.NewCertPool()
	roots.AddCert(cert.Certificate())
	alpn := []string{"hypomux-probe"}
	server, err := quic.Listen("udp4", "127.0.0.1:0", &quic.Config{TLSConfig: &tls.Config{
		Certificates: cert.TLS.Certificates, NextProtos: alpn, MinVersion: tls.VersionTLS13,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close(ctx)
	ctrl, c, err := hot.associate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	defer c.Close()
	target := server.LocalAddr().String()
	client, err := quic.NewEndpoint(socks.NewAssociatePacketConn(c, M.ParseSocksaddr(target), ctrl), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(ctx)
	conn, err := client.Dial(ctx, "udp4", target, &quic.Config{TLSConfig: &tls.Config{
		RootCAs: roots, ServerName: "example.com", NextProtos: alpn, MinVersion: tls.VersionTLS13,
	}})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := server.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stream, err := conn.NewStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	send := func(s *quic.Stream, b []byte) {
		t.Helper()
		s.SetWriteContext(ctx)
		if _, err := s.Write(b); err != nil {
			t.Fatal(err)
		}
		if err := s.CloseWrite(); err != nil {
			t.Fatal(err)
		}
	}
	recv := func(s *quic.Stream, b []byte) {
		t.Helper()
		s.SetReadContext(ctx)
		if got, err := io.ReadAll(s); err != nil || !bytes.Equal(got, b) {
			t.Fatal("transfer mismatch", len(got), err)
		}
	}
	request, reply := bytes.Repeat([]byte("ping"), 2048), bytes.Repeat([]byte("pong"), 4096)
	send(stream, request)
	in, err := peer.AcceptStream(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recv(in, request)
	send(in, reply)
	recv(stream, reply)
	t.Log("verified QUIC through live session + real SOCKS5", len(request), len(reply))
}

// Exercise a real Windows adapter address without a second host. The
// temporary responder only replies to itself. No system routing changes.
func TestRealProxyLANBinding(t *testing.T) {
	name := os.Getenv("HYPOMUX_TEST_PROXY_LAN_ADAPTER")
	if name == "" {
		t.Skip("set HYPOMUX_TEST_PROXY_LAN_ADAPTER to test the host's own private IPv4 address")
	}
	nic, err := net.InterfaceByName(name)
	if err != nil {
		t.Fatal(err)
	}
	addrs, err := nic.Addrs()
	if err != nil {
		t.Fatal(err)
	}
	var ip string
	for _, a := range addrs {
		addr, err := netip.ParsePrefix(a.String())
		if err == nil && addr.Addr().Is4() && addr.Addr().IsPrivate() {
			ip = addr.Addr().String()
			break
		}
	}
	if ip == "" {
		t.Fatal("no private address on selected adapter")
	}
	p := testProxyUDP(t, "4", net.JoinHostPort(ip, "0"), func(b []byte) []byte {
		if len(b) >= 20 {
			b[0] = 1
		}
		return b
	})
	p.spec.ID, p.spec.Name = strings.Repeat("a", 24), "private"
	rule := routing.Rule{MatchType: routing.MatchIP, Value: "127.0.0.1/32", Outbound: "proxy_" + p.spec.ID + "_direct"}
	lease := &tunRoutes{cancel: func() {}, failed: make(chan struct{})}
	t.Cleanup(lease.close)
	h, err := startLiveProxies(lease, networkPlan{rules: []routing.Rule{rule}}, []routing.ProxyServer{{ProxySpec: p.spec}}, nil, AdapterView{Address: ip, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	hot := testUpstreamClient(h.listener.Addr())
	hot.spec.Username, hot.password = h.current.Load().bindings[rule.Outbound], h.password
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	got := checkProxyUDP(ctx, hot, []string{"test.invalid:3478"})
	if got.Status != "ok" {
		t.Fatal(got)
	}
	t.Log("LAN self-test, verified UDP through system adapter and live proxy", name, got)
}
