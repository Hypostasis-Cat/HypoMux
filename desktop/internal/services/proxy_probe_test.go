package services

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/common/varbin"
	"github.com/sagernet/sing/protocol/socks/socks5"
)

func testUpstreamClient(addr net.Addr) upstreamClient {
	ip := addr.(*net.TCPAddr)
	return upstreamClient{spec: routing.ProxySpec{Address: ip.IP.String(), Port: ip.Port, Protocol: "socks5"}, tcp: N.SystemDialer, udp: N.SystemDialer}
}

func TestProxyProbeTLSAndAuth(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	targets := proxyProbeTargets{https: server.Listener.Addr().String(), tls: &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12}}
	addr, err := net.ResolveTCPAddr("tcp", startTestSOCKS5(t))
	if err != nil {
		t.Fatal(err)
	}
	p := testUpstreamClient(addr)
	p.spec.TCPOnly = true
	result, err := probeProxy(t.Context(), p, targets)
	if err != nil || result.Port.Status != "ok" || result.TCP.Status != "ok" || result.UDP.Status != "disabled" {
		t.Fatal(result, err)
	}
	targets.tls = &tls.Config{RootCAs: roots, ServerName: "wrong.example", MinVersion: tls.VersionTLS12}
	result, err = probeProxy(t.Context(), p, targets)
	if err != nil || result.TCP.Status != "tls" {
		t.Fatal(result, err)
	}
	p.spec.Username, p.password = "user", "secret"
	result, err = probeProxy(t.Context(), p, targets)
	if err != nil || result.TCP.Status != "auth" {
		t.Fatal("accepted anonymous downgrade", result, err)
	}
	httpProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(407) }))
	p = testUpstreamClient(httpProxy.Listener.Addr())
	p.spec.Protocol = "http"
	result, err = probeProxy(t.Context(), p, targets)
	if err != nil || result.TCP.Status != "auth" || result.UDP.Status != "unsupported" {
		t.Fatal(result, err)
	}
	httpProxy.Close()
	result, err = probeProxy(t.Context(), p, targets)
	if err != nil || result.Port.Status != "unreachable" || result.TCP.Status != "skipped" {
		t.Fatal(result, err)
	}
}

// The relay never contacts a remote host. It preserves the SOCKS envelope
// and either echoes the payload or returns a STUN success with a chosen ID.
func testProxyUDP(t *testing.T, network, address string, reply func([]byte) []byte) upstreamClient {
	t.Helper()
	l, err := net.Listen("tcp"+network, address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	udp, err := net.ListenPacket("udp"+network, address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udp.Close() })
	// Even the opt-in LAN test accepts traffic only from this host and
	// only echoes data to that same address. It never forwards to a peer.
	own := l.Addr().(*net.TCPAddr).IP
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			if !c.RemoteAddr().(*net.TCPAddr).IP.Equal(own) {
				c.Close()
				continue
			}
			go func() {
				defer c.Close()
				r := varbin.StubReader(c)
				if _, err := socks5.ReadAuthRequest(r); err != nil {
					return
				}
				if socks5.WriteAuthResponse(c, socks5.AuthResponse{}) != nil {
					return
				}
				req, err := socks5.ReadRequest(r)
				if err != nil || req.Command != socks5.CommandUDPAssociate || !req.Destination.Addr.IsUnspecified() || req.Destination.Port != 0 {
					return
				}
				bind := M.SocksaddrFromNet(udp.LocalAddr()).Unwrap()
				bind.Addr = req.Destination.Addr
				if socks5.WriteResponse(c, socks5.Response{Bind: bind}) != nil {
					return
				}
				io.Copy(io.Discard, c)
			}()
		}
	}()
	go func() {
		var buf [2048]byte
		for {
			n, from, err := udp.ReadFrom(buf[:])
			if err != nil {
				return
			}
			if n < 4 || !from.(*net.UDPAddr).IP.Equal(own) {
				continue
			}
			r := bytes.NewReader(buf[3:n])
			if _, err = M.SocksaddrSerializer.ReadAddrPort(r); err != nil {
				continue
			}
			size := n - r.Len()
			body := reply(buf[size:n])
			udp.WriteTo(append(buf[:size], body...), from)
		}
	}()
	return testUpstreamClient(l.Addr())
}

func TestProxyUDPRequiresMatchingSTUN(t *testing.T) {
	for _, tc := range []struct{ name, want string }{{"matching", "ok"}, {"wrong-id", "no_reply"}, {"echo", "no_reply"}} {
		t.Run(tc.name, func(t *testing.T) {
			p := testProxyUDP(t, "4", "127.0.0.1:0", func(b []byte) []byte {
				if len(b) >= 20 && tc.name != "echo" {
					b[0] = 1 // STUN Binding success
					if tc.name == "wrong-id" {
						b[8] ^= 1
					}
				}
				return b
			})
			ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
			defer cancel()
			if got := checkProxyUDP(ctx, p, []string{"test.invalid:3478"}); got.Status != tc.want {
				t.Fatal(got)
			}
		})
	}
}
