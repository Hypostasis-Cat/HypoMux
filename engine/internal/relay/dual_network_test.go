//go:build windows && multipathintegration

package relay

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/netbind"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Resolve once per family so both handshakes use the same IP and SNI. Apply
// the gateway's public egress policy before even the direct control dial.
func gatewayTLSTarget(t *testing.T, node netip.Addr, host, family string) netip.AddrPort {
	t.Helper()
	key := "HYPOMUX_GATEWAY_TLS_IPV" + family
	literal := strings.TrimSpace(os.Getenv(key))
	if literal == "" && host == "dns.alidns.com" {
		// Reproduce the original DoH endpoint check on request.
		literal = map[string]string{"4": "223.5.5.5", "6": "2400:3200::1"}[family]
	}
	var addresses []netip.Addr
	if literal != "" {
		ip, err := netip.ParseAddr(literal)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		addresses = []netip.Addr{ip}
	} else {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		var err error
		addresses, err = net.DefaultResolver.LookupNetIP(ctx, "ip"+family, host)
		if err != nil {
			t.Fatalf("resolve %s: %v; set %s to its public IPv%s address", host, err, key, family)
		}
	}
	for _, ip := range addresses {
		dst := netip.AddrPortFrom(ip, 443)
		if ip.Is4() == (family == "4") && policy.DualTarget(node, dst) == nil {
			return dst
		}
	}
	t.Fatalf("%s has no allowed public IPv%s target in %v; check for Fake-IP DNS or set %s", host, family, addresses, key)
	return netip.AddrPort{}
}

// An opt-in check against an ordinary HTTPS site. Both the direct control
// and gateway egress use the same dialer. The paired tunnel and SOCKS
// listener stay on IPv4 loopback.
func TestDualGatewayPublicTLS(t *testing.T) {
	if os.Getenv("HYPOMUX_GATEWAY_PUBLIC_TLS") != "1" {
		t.Skip("set HYPOMUX_GATEWAY_PUBLIC_TLS=1 on a dual-stack host")
	}
	host := strings.TrimSpace(os.Getenv("HYPOMUX_GATEWAY_TLS_HOST"))
	if host == "" {
		host = "www.qq.com"
	}
	adapter := os.Getenv("HYPOMUX_NETWORK_TEST_ADAPTER")
	egress6 := os.Getenv("HYPOMUX_GATEWAY_EGRESS6_INTERFACE")
	var nic *net.Interface
	if adapter != "" {
		if egress6 != "" {
			t.Fatal("set only one of HYPOMUX_NETWORK_TEST_ADAPTER and HYPOMUX_GATEWAY_EGRESS6_INTERFACE")
		}
		var err error
		nic, err = net.InterfaceByName(adapter)
		if err != nil {
			t.Fatal(err)
		}
		egress6 = adapter
	}
	client, server := gatewayTestIdentities(t)
	local := netip.MustParseAddrPort("127.0.0.1:0")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := Listen(Config{Listen: local, Transport: carrier.TCP, Identity: server,
		PublicIP: netip.MustParseAddr("9.9.9.9"), Dynamic: true, DualStack: true, Egress6Interface: egress6})
	if err != nil {
		t.Fatal(err)
	}
	// The legacy all-family test override needs an extra IPv4 hook.
	// IPv6 always exercises the production dialer.
	if nic != nil {
		dial := s.dialTCP
		s.dialTCP = func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp4" {
				return dial(ctx, network, address)
			}
			d := net.Dialer{Timeout: 4 * time.Second, Control: netbind.Interface(nic.Index, false)}
			return d.DialContext(ctx, network, address)
		}
		t.Log("Gateway egress adapter:", adapter)
	} else if egress6 != "" {
		t.Log("Gateway egress: IPv4 system default, IPv6 interface", egress6)
	} else {
		t.Log("Gateway egress: system default")
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for _, family := range []string{"6", "4"} {
		t.Run("IPv"+family, func(t *testing.T) {
			dst := gatewayTLSTarget(t, s.cfg.PublicIP, host, family)
			t.Logf("target=%s SNI=%s", dst, host)
			config := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
			// Keep the tunnel check running even if the control failed. Neither
			// a working control nor a working tunnel can mask the other's failure.
			t.Run("direct", func(t *testing.T) {
				conn, err := s.dialTCP(t.Context(), "tcp"+family, dst.String())
				if err != nil {
					t.Fatalf("direct TCP failed before any tunnel; check egress route and peer: %v", err)
				}
				defer conn.Close()
				secure := tls.Client(conn, config)
				_ = secure.SetDeadline(time.Now().Add(10 * time.Second))
				if err := secure.HandshakeContext(t.Context()); err != nil {
					t.Fatalf("direct TLS failed without HypoMux forwarding; check egress route, TUN and peer: %v", err)
				}
				_ = secure.Close()
			})
			ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
			defer cancel()
			proxy, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(local))
			if err != nil {
				t.Fatal(err)
			}
			defer proxy.Close()
			auth := remoteclient.NewCredentials()
			watch := new(flow.Monitor)
			gateway := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true,
				Sources:    []carrier.Source{{IP: local.Addr()}, {IP: local.Addr()}},
				Transports: []string{remoteclient.Split, remoteclient.Split}, Options: flow.Options{Live: watch}}
			for i := range gateway.Sources {
				watch.Sample(i, i+1, time.Now())
			}
			result := make(chan error, 1)
			go func() {
				c, err := proxy.AcceptTCP()
				if err == nil {
					_, err = gateway.ServeSOCKS(ctx, c, auth)
				}
				result <- err
			}()
			app, err := remoteclient.DialSOCKS(ctx, proxy.Addr().(*net.TCPAddr).AddrPort(), dst, auth)
			if err != nil {
				t.Fatalf("gateway SOCKS: %v", err)
			}
			defer app.Close()
			_ = app.SetDeadline(time.Now().Add(10 * time.Second))
			secure := tls.Client(app, config)
			if err := secure.HandshakeContext(ctx); err != nil {
				_ = app.Close()
				select {
				case bridgeErr := <-result:
					t.Fatalf("gateway TLS: %v, bridge: %v", err, bridgeErr)
				case <-time.After(time.Second):
					t.Fatalf("gateway TLS: %v", err)
				}
			}
			var tracks, carrying int
			for i := range gateway.Sources {
				p := watch.Sample(i, i+1, time.Now())
				tracks += p.TCP
				if p.UpBPS+p.DownBPS > 0 {
					carrying++
				}
			}
			if tracks == 0 || carrying == 0 {
				t.Fatal("no live TCP path during verified handshake")
			}
			t.Logf("IPv4 tunnel paths active=%d carrying payload=%d, verified TLS peer %s", tracks, carrying, host)
			_ = secure.Close()
			select {
			case <-result:
			case <-time.After(5 * time.Second):
				t.Fatal("gateway client did not stop")
			}
		})
	}
}
