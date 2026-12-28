package services

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func testHotClient(t *testing.T, p routing.ProxyServer) (upstreamClient, *liveProxies) {
	t.Helper()
	r := routing.Rule{MatchType: routing.MatchIP, Value: "127.0.0.1/32", Outbound: "proxy_" + p.ID + "_direct"}
	lease := &tunRoutes{cancel: func() {}, failed: make(chan struct{})}
	t.Cleanup(lease.close)
	h, err := startLiveProxies(lease, networkPlan{rules: []routing.Rule{r}}, []routing.ProxyServer{p}, nil, AdapterView{})
	if err != nil {
		t.Fatal(err)
	}
	client := testUpstreamClient(h.listener.Addr())
	client.spec.Username, client.password = h.current.Load().bindings[r.Outbound], h.password
	return client, h
}

func TestProxyHotUDPAndSessionAuth(t *testing.T) {
	for _, tc := range []struct{ network, addr string }{{"4", "127.0.0.1:0"}, {"6", "[::1]:0"}} {
		t.Run(tc.addr, func(t *testing.T) {
			if tc.network == "6" {
				l, e := net.Listen("tcp6", tc.addr)
				if e != nil {
					t.Skip("IPv6 loopback unavailable")
				}
				l.Close()
			}
			srv := testProxyUDP(t, tc.network, tc.addr, func(b []byte) []byte { return b })
			p := routing.ProxyServer{ProxySpec: srv.spec}
			p.ID, p.Name = strings.Repeat("a", 24), "fixture"
			addr, _ := routing.ProxyAddress(p.Address, p.Port)
			if proxyListenerName(addr) == "" {
				p.Process = "fixture.exe"
			}
			client, h := testHotClient(t, p)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			bad := client
			bad.password = "wrong-session"
			if _, _, err := bad.associate(ctx); !errors.Is(err, errProxyAuth) {
				t.Fatal("wrong session accepted", err)
			}
			ctrl, udp, err := client.associate(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer ctrl.Close()
			defer udp.Close()
			roundTrip := func() {
				t.Helper()
				udp.SetDeadline(time.Now().Add(2 * time.Second))
				msg := append([]byte{0, 0, 0, 1, 127, 0, 0, 1, 1, 187}, bytes.Repeat([]byte{7}, 1350)...)
				if _, err := udp.Write(msg); err != nil {
					t.Fatal(err)
				}
				buf := make([]byte, 2048)
				if n, err := udp.Read(buf); err != nil || !bytes.Equal(msg, buf[:n]) {
					t.Fatal("datagram mismatch", n, err)
				}
			}
			roundTrip()
			toggle := func(off bool) {
				t.Helper()
				p.TCPOnly = off
				_, apply, err := h.prepare(h.network.rules, []routing.ProxyServer{p})
				if err != nil || apply == nil {
					t.Fatal("cannot change UDP", err)
				}
				apply()
			}
			toggle(true)
			if _, _, err = client.associate(ctx); !errors.Is(err, errProxyRefused) {
				t.Fatal("new UDP association was not blocked", err)
			}
			roundTrip()
			toggle(false)
			fresh, next, err := client.associate(ctx)
			if err != nil {
				t.Fatal("failed to re-enable UDP", err)
			}
			fresh.Close()
			next.Close()
		})
	}
}
