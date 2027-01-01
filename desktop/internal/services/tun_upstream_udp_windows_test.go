//go:build windows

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
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/usersecret"
	"golang.org/x/net/quic"
)

func TestUpstreamRouterWithBusyUDPProbePort(t *testing.T) {
	probe := listenUpstreamTest(t)
	// Reproduce a free TCP port whose UDP counterpart is already in use.
	// Windows may already exclude the UDP port, which exercises the same case.
	if busy, err := net.ListenPacket("udp4", probe.Addr().String()); err == nil {
		defer busy.Close()
	}
	target, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	exe, err := resolveRuntimeAsset("sing-box.exe")
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{"outbounds": []any{map[string]any{"type": "direct"}}}
	entry := startUpstreamRouterBox(t, probe, exe, filepath.Join(t.TempDir(), "router.json"), doc, target.LocalAddr().(*net.UDPAddr).Port)
	client, err := net.Dial("udp4", entry)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Write([]byte("probe")); err != nil {
		t.Fatal(err)
	}
	target.SetReadDeadline(time.Now().Add(3 * time.Second))
	var buf [16]byte
	if n, _, err := target.ReadFrom(buf[:]); err != nil || string(buf[:n]) != "probe" {
		t.Fatalf("UDP forwarder %s: got %q, err %v", entry, buf[:n], err)
	}
}

// Real QUIC over the generated SOCKS5 outbound. The LAN fixture keeps
// every socket on loopback. NIC and pool cases require a Core SOCKS hop.
// Only the authenticated upstream can send from 127.0.0.3.
func TestUpstreamSOCKS5QUIC(t *testing.T) {
	for _, name := range []string{"local", "direct", "nic_a", "aggregation", "default"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
			cert := httptest.NewTLSServer(nil)
			defer cert.Close()
			roots := x509.NewCertPool()
			roots.AddCert(cert.Certificate())
			alpn := []string{"hypomux-test"}
			server, err := quic.Listen("udp4", "127.0.0.1:0", &quic.Config{TLSConfig: &tls.Config{
				Certificates: cert.TLS.Certificates, NextProtos: alpn, MinVersion: tls.VersionTLS13,
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close(t.Context())
			dest := int(server.LocalAddr().Port())

			l := listenUpstreamTest(t)
			p := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("e", 24), Name: "fixture", Protocol: "socks5",
				Address: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Username: "test", Process: "sing-box.exe"}}
			source, transport := "127.0.0.1", ""
			via := name
			if name == "local" || name == "default" {
				via = "direct"
			} else {
				p.Address, p.Process = "192.168.1.10", ""
				source = "127.0.0.2"
			}
			var activity *EngineService
			if via == "nic_a" {
				ensureRuntimeBindingTestCore(t)
				activity, transport = startProxyActivityCore(t, source)
			} else if via != "direct" {
				adapters := []AdapterView{{ID: "a", Name: "a", Address: source, Selected: true, Operational: true, Weight: 1}}
				s, _ := startLoopbackProxy(t, &adapters)
				transport = net.JoinHostPort("127.0.0.1", strconv.Itoa(s.settings.Get().SOCKSPort))
			}
			p.PasswordBlob, err = usersecret.Seal(p.ProxySpec, "fixture")
			if err != nil {
				t.Fatal(err)
			}
			exe, err := resolveRuntimeAsset("sing-box.exe")
			if err != nil {
				t.Fatal(err)
			}
			startUpstreamBox(t, l, nil, exe, filepath.Join(t.TempDir(), "upstream.json"), map[string]any{
				"inbounds": []any{map[string]any{"type": "socks", "listen": "127.0.0.1", "listen_port": p.Port,
					"users": []any{map[string]any{"username": p.Username, "password": "fixture"}}}},
				"outbounds": []any{map[string]any{"type": "direct", "tag": "relay", "inet4_bind_address": "127.0.0.3"}},
				"route": map[string]any{"rules": []any{
					map[string]any{"network": "udp", "source_ip_cidr": source + "/32", "ip_cidr": "127.0.0.1/32", "port": dest, "outbound": "relay"},
					map[string]any{"action": "reject"},
				}},
			})
			path := upstreamTestRoute{via: via, transport: transport, udpTarget: dest, hot: rulepublish.New(t.TempDir(), nil), asDefault: name == "default"}
			if activity != nil {
				path.observe = &activity.activeTUN
			}
			switch name {
			case "direct":
				path.match = routing.MatchProcess
			case "aggregation":
				path.match = routing.MatchDomain
			}
			entry := startUpstreamRouter(t, p, path)
			client, err := quic.Listen("udp4", "127.0.0.1:0", nil)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close(t.Context())
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			c, err := client.Dial(ctx, "udp4", entry, &quic.Config{TLSConfig: &tls.Config{
				RootCAs: roots, ServerName: "example.com", NextProtos: alpn, MinVersion: tls.VersionTLS13,
			}})
			if err != nil {
				t.Fatal(err)
			}
			peer, err := server.Accept(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if peer.RemoteAddr().Addr().Unmap() != netip.MustParseAddr("127.0.0.3") {
				t.Fatal("QUIC bypassed the UDP relay", peer.RemoteAddr())
			}
			stream, err := c.NewStream(ctx)
			if err != nil {
				t.Fatal(err)
			}
			send := func(s *quic.Stream, data []byte) {
				t.Helper()
				s.SetWriteContext(ctx)
				if _, err := s.Write(data); err != nil {
					t.Fatal(err)
				}
				if err := s.CloseWrite(); err != nil {
					t.Fatal(err)
				}
			}
			receive := func(s *quic.Stream, want []byte) {
				t.Helper()
				s.SetReadContext(ctx)
				if got, err := io.ReadAll(s); err != nil || !bytes.Equal(got, want) {
					t.Fatalf("QUIC data mismatch: %d/%d bytes: %v", len(got), len(want), err)
				}
			}
			request, reply := bytes.Repeat([]byte("ping"), 2048), bytes.Repeat([]byte("pong"), 4096)
			send(stream, request)
			in, err := peer.AcceptStream(ctx)
			if err != nil {
				t.Fatal(err)
			}
			receive(in, request)
			send(in, reply)
			receive(stream, reply)
			if activity != nil {
				snapshot, err := activity.Connections()
				views := snapshot.Connections
				if err != nil || len(views) != 1 || views[0].Protocol != "udp" || views[0].ProxyName != p.Name ||
					views[0].RemotePort != strconv.Itoa(dest) || views[0].Adapter != "loopback" {
					t.Fatal("expected a single application flow without UDP relay or control sockets", views, err)
				}
			}
		})
	}
}

// The target is listening and route.final is direct. A missing guard or
// retry around the failed SOCKS handshake would deliver the probe to it.
func TestUpstreamUDPFailureDoesNotGoDirect(t *testing.T) {
	for _, kind := range []string{"http", "default-http", "tcp-only", "command-refused", "offline"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
			target, err := net.ListenPacket("udp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer target.Close()
			l := listenUpstreamTest(t).(*net.TCPListener)
			p := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("f", 24), Name: "fixture",
				Protocol: "socks5", TCPOnly: kind == "tcp-only", Address: "192.168.1.10", Port: l.Addr().(*net.TCPAddr).Port}}
			if kind == "http" || kind == "default-http" {
				p.Protocol = "http"
			}
			entry := startUpstreamRouter(t, p, upstreamTestRoute{
				via: "direct", udpTarget: target.LocalAddr().(*net.UDPAddr).Port,
				hot: rulepublish.New(t.TempDir(), nil), asDefault: kind == "default-http",
			})
			if kind == "offline" {
				l.Close()
			}
			client, err := net.Dial("udp4", entry)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if _, err := client.Write(bytes.Repeat([]byte{42}, 1200)); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "command-refused":
				l.SetDeadline(time.Now().Add(3 * time.Second))
				c, err := l.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				c.SetDeadline(time.Now().Add(2 * time.Second))
				var b [255]byte
				if _, err := io.ReadFull(c, b[:2]); err != nil || b[0] != 5 || b[1] == 0 {
					t.Fatal("missing SOCKS5 greeting", err)
				}
				if _, err := io.ReadFull(c, b[:b[1]]); err != nil {
					t.Fatal(err)
				}
				if _, err := c.Write([]byte{5, 0}); err != nil {
					t.Fatal(err)
				}
				if _, err := io.ReadFull(c, b[:4]); err != nil || b[0] != 5 || b[1] != 3 {
					t.Fatal("missing UDP ASSOCIATE", err)
				}
				size := 6
				if b[3] == 4 {
					size = 18
				}
				if _, err := io.ReadFull(c, b[:size]); err != nil {
					t.Fatal(err)
				}
				if _, err := c.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
					t.Fatal(err)
				}
			case "http", "default-http", "tcp-only":
				l.SetDeadline(time.Now().Add(450 * time.Millisecond))
				if c, err := l.Accept(); err == nil {
					c.Close()
					t.Fatal("UDP tried to use a TCP-only proxy")
				} else if e, ok := err.(net.Error); !ok || !e.Timeout() {
					t.Fatal(err)
				}
			}
			target.SetReadDeadline(time.Now().Add(650 * time.Millisecond))
			if _, peer, err := target.ReadFrom(make([]byte, 1500)); err == nil {
				t.Fatal("unexpected direct UDP from", peer)
			} else if e, ok := err.(net.Error); !ok || !e.Timeout() {
				t.Fatal(err)
			}
		})
	}
}
