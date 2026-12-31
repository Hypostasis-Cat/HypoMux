//go:build windows

package services

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/usersecret"
	"golang.org/x/net/proxy"
)

func serveHotTest(l net.Listener, handler func(net.Conn)) *atomic.Int32 {
	count := new(atomic.Int32)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			count.Add(1)
			go handler(c)
		}
	}()
	return count
}

// One sing-box process and a persistent TCP connection span the whole
// edit sequence, including a failed profile write and a change of server.
func TestProxyHotPublish(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	pub := rulepublish.New(t.TempDir(), nil)
	first, second, target := listenUpstreamTest(t), listenUpstreamTest(t), listenUpstreamTest(t)
	a, b := serveHotTest(first, serveTestSOCKS5), serveHotTest(second, serveTestSOCKS5)
	delivered := serveHotTest(target, func(c net.Conn) { defer c.Close(); io.Copy(c, c) })
	p := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("a", 24), Address: "127.0.0.1", Name: "one", Protocol: "socks5", Port: first.Addr().(*net.TCPAddr).Port}}
	entry := startUpstreamRouter(t, p, upstreamTestRoute{via: "direct", hot: pub})
	d, err := proxy.SOCKS5("tcp", entry, nil, &net.Dialer{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	connect := func() (net.Conn, error) {
		return d.(proxy.ContextDialer).DialContext(t.Context(), "tcp", target.Addr().String())
	}
	echo := func(c net.Conn) {
		t.Helper()
		c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte("hello")); err != nil {
			t.Fatal(err)
		}
		var buf [5]byte
		if _, err := io.ReadFull(c, buf[:]); err != nil || string(buf[:]) != "hello" {
			t.Fatalf("lost connection: %q %v", buf, err)
		}
	}
	open := func() net.Conn {
		t.Helper()
		c, err := connect()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		echo(c)
		return c
	}
	original := open()
	if a.Load() != 1 || b.Load() != 0 {
		t.Fatal("wrong initial route")
	}
	rules := []routing.Rule{{MatchType: routing.MatchIP, Value: "127.0.0.1/32", Outbound: "proxy_" + p.ID + "_direct"}}
	ok := func() error { return nil }
	failure := errors.New("profile write failed")
	initial := p
	p.Port = second.Addr().(*net.TCPAddr).Port
	if published, err := pub.Commit(rules, nil, nil, ok, func() error { return failure }, p); published || !errors.Is(err, failure) {
		t.Fatal(published, err)
	}
	open().Close()
	if a.Load() != 2 || b.Load() != 0 {
		t.Fatal("a failed edit switched upstream")
	}
	if restart, why := pub.RestartRequirement(rules, nil, initial); restart {
		t.Fatal("rollback failed", why)
	}
	save := func(servers ...routing.ProxyServer) {
		t.Helper()
		published, err := pub.Commit(rules, nil, nil, ok, ok, servers...)
		restart, why := pub.RestartRequirement(rules, nil, servers...)
		if err != nil || !published || restart {
			t.Fatalf("published=%v restart=%q err=%v", published, why, err)
		}
	}
	save(p)
	echo(original)
	open().Close()
	if a.Load() != 2 || b.Load() != 1 {
		t.Fatal("new connections did not switch", a.Load(), b.Load())
	}
	p.TCPOnly = true
	save(p)
	q := initial
	q.Name, q.ID = "two", strings.Repeat("b", 24)
	rules[0].Outbound = "proxy_" + q.ID + "_direct"
	save(p, q)
	until := time.Now().Add(4 * time.Second)
	for {
		beforeA, beforeB := a.Load(), b.Load()
		c, err := connect()
		if err == nil {
			echo(c)
			c.Close()
			if a.Load() > beforeA {
				break
			}
			if b.Load() == beforeB {
				t.Fatal("proxy switch fell through to direct")
			}
		}
		if time.Now().After(until) {
			t.Fatal("watched rule did not change proxy", err)
		}
		time.Sleep(40 * time.Millisecond)
	}
	echo(original)
	first.Close()
	before := delivered.Load()
	if c, err := connect(); err == nil {
		// The inbound can acknowledge SOCKS before dialing the destination.
		c.SetDeadline(time.Now().Add(3 * time.Second))
		_, _ = c.Write([]byte("offline"))
		var reply [1]byte
		n, _ := c.Read(reply[:])
		c.Close()
		if n != 0 {
			t.Fatal("closed upstream still reached target")
		}
	}
	if delivered.Load() != before {
		t.Fatal("offline proxy leaked to direct")
	}
	echo(original)
}

// Start Core's loopback SOCKS channels only. No tun.activate or OS proxy.
func startProxyActivityCore(t *testing.T, source string) (*EngineService, string) {
	t.Helper()
	s := &EngineService{client: engineclient.New(), settings: config.New(), runtimeBindingMode: "tun"}
	t.Cleanup(func() { s.client.Close() })
	if _, err := s.client.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}
	var started engineStartResult
	if err := s.client.Request(t.Context(), "engine.start", map[string]any{
		"mode": "tun_tcp_pool", "sparse_nic_channels": true,
		"adapters": []map[string]any{{"name": "loopback", "source_ip": source}},
		"channels": []networkplan.Channel{
			{Name: "aggregation", Adapters: []string{"loopback"}},
			{Name: "nic_a", Adapters: []string{"loopback"}},
		},
	}, &started); err != nil {
		t.Fatal(err)
	}
	return s, started.Endpoints.Channels["nic_a"]
}

// The app reaches sing-box through a loopback SOCKS input. Core sees either
// no connections or the private proxy hop, never the original app target.
func TestProxyActivityWithLiveCore(t *testing.T) {
	ensureRuntimeBindingTestCore(t)
	for _, name := range []string{"process", "default", "nic"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
			pub := rulepublish.New(t.TempDir(), nil)
			upstream, target := listenUpstreamTest(t), listenUpstreamTest(t)
			proxied := serveHotTest(upstream, serveTestSOCKS5)
			serveHotTest(target, func(c net.Conn) { defer c.Close(); io.Copy(c, c) })
			p := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("d", 24), Name: "Office",
				Address: "192.168.0.12", Port: upstream.Addr().(*net.TCPAddr).Port, Protocol: "socks5"}}
			if name == "default" {
				p.Address = "127.0.0.1"
			}
			s, transport := startProxyActivityCore(t, "127.0.0.1")
			route := upstreamTestRoute{via: "direct", hot: pub,
				match: routing.MatchProcess, asDefault: name == "default", observe: &s.activeTUN}
			if name == "nic" {
				route.via, route.transport = "nic_a", transport
			}
			entry := startUpstreamRouter(t, p, route)
			dialer, err := proxy.SOCKS5("tcp", entry, nil, &net.Dialer{Timeout: 2 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			open := func() (net.Conn, error) {
				c, err := dialer.(proxy.ContextDialer).DialContext(t.Context(), "tcp", target.Addr().String())
				if err != nil {
					return nil, err
				}
				c.SetDeadline(time.Now().Add(2 * time.Second))
				_, err = c.Write([]byte("echo"))
				var buf [4]byte
				if err == nil {
					_, err = io.ReadFull(c, buf[:])
				}
				if err != nil {
					c.Close()
					return nil, err
				}
				return c, nil
			}
			c, err := open()
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if proxied.Load() != 1 {
				t.Fatal("connection bypassed proxy")
			}
			var previous uint64
			for range 2 {
				snapshot, err := s.Connections()
				if err != nil {
					t.Fatal(err)
				}
				views := snapshot.Connections
				if len(views) != 1 || views[0].ProxyName != "Office" || views[0].Target != target.Addr().String() ||
					!strings.EqualFold(views[0].Process, filepath.Base(os.Args[0])) || views[0].BytesDown < 4 ||
					views[0].ID == 0 || (previous != 0 && previous != views[0].ID) {
					t.Fatalf("missing proxied application: %+v", views)
				}
				if name == "nic" && (views[0].Adapter != "loopback" || views[0].Outbound != "adapter") {
					t.Fatal("missing actual Core egress", views)
				}
				previous = views[0].ID
			}
			if name != "default" {
				return
			}
			// A default-only server still participates in hot edits.
			second := listenUpstreamTest(t)
			next := serveHotTest(second, serveTestSOCKS5)
			p.Port = second.Addr().(*net.TCPAddr).Port
			ok := func() error { return nil }
			if published, err := pub.Commit(nil, nil, nil, ok, ok, p); err != nil || !published {
				t.Fatal("default-only server did not update", err)
			}
			fresh, err := open()
			if err != nil {
				t.Fatal(err)
			}
			fresh.Close()
			if next.Load() != 1 || proxied.Load() != 1 {
				t.Fatal("wrong default after editing server")
			}
			rules := []routing.Rule{{MatchType: routing.MatchIP, Value: "127.0.0.1/32", Outbound: "reject"}}
			if published, err := pub.Commit(rules, nil, nil, ok, ok, p); err != nil || !published {
				t.Fatal("could not publish manual override", err)
			}
			until := time.Now().Add(3 * time.Second)
			for {
				if attempt, err := open(); err != nil {
					break
				} else {
					attempt.Close()
				}
				if time.Now().After(until) {
					t.Fatal("manual reject did not precede default proxy")
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
}

func TestProxyLiveTUNConfigAndRestart(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	pub := rulepublish.New(t.TempDir(), nil)
	lease := &tunRoutes{cancel: func() {}, failed: make(chan struct{})}
	t.Cleanup(lease.close)
	srv := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("b", 24), Name: "lan", Address: "192.168.0.13", Port: 1080, Protocol: "socks5", Username: "test-account"}}
	var err error
	srv.PasswordBlob, err = usersecret.Seal(srv.ProxySpec, "upstream-fixture-only")
	if err != nil {
		t.Fatal(err)
	}
	servers := []routing.ProxyServer{srv}
	channels := map[string]string{"aggregation": "127.0.0.1:43981", "nic_a": "127.0.0.1:43982"}
	h, err := startLiveProxies(lease, networkPlan{}, servers, channels, AdapterView{Address: "192.168.0.11"})
	if err != nil {
		t.Fatal(err)
	}
	opts := tunConfigOptions{DNSPolicy: "system", IPv4Address: "172.23.101.1/30", IPv6Available: true, GuardRemoteIPv6: true, Proxies: servers, Rules: &tunRulePlan{publisher: pub}, liveProxies: h}
	exe, path, _, err := writeSingBoxConfigWithOptions(channels, AdapterView{}, dnsResolveResult{}, nil, compatibilityPlan{}, true, opts)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Join(filepath.Dir(path), "rule-sets") != pub.Directory() {
		t.Fatal("runtime config must use the active rule publisher's profile")
	}
	check := func() {
		t.Helper()
		if out, err := exec.Command(exe, "check", "-c", path).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		raw, err := os.ReadFile(path)
		if err != nil || !bytes.Contains(raw, []byte(h.password)) || !bytes.Contains(raw, []byte("hypomux-proxy-scope")) || bytes.Contains(raw, []byte(srv.Address)) || bytes.Contains(raw, []byte("upstream-fixture-only")) {
			t.Fatal("invalid live TUN config", err)
		}
		manifest, err := os.ReadFile(pub.ManifestPath())
		if err != nil || bytes.Contains(manifest, []byte(h.password)) || bytes.Contains(manifest, []byte(srv.Username)) || bytes.Contains(manifest, []byte(servers[0].PasswordBlob)) {
			t.Fatal("secret found in watch manifest", err)
		}
	}
	check()
	rules := []routing.Rule{{MatchType: routing.MatchIP, Value: "2001:db8::/32", Outbound: "proxy_" + srv.ID + "_nic_a"}}
	ok := func() error { return nil }
	if published, err := pub.Commit(rules, nil, nil, ok, ok, servers...); err != nil || !published {
		t.Fatal("first LAN route not published", err)
	}
	check()
	last := h.current.Load()
	if len(last.clients) != 1 {
		t.Fatal("missing live route")
	}
	// A newly bound local process cannot be pinned in a running main config.
	local := listenUpstreamTest(t)
	next := routing.ProxyServer{ProxySpec: srv.ProxySpec}
	next.Address, next.Port, next.Username = "127.0.0.1", local.Addr().(*net.TCPAddr).Port, ""
	if published, err := pub.Commit(rules, nil, nil, ok, ok, next); err != nil || published {
		t.Fatal("new process should require restart", err)
	}
	if restart, reason := pub.RestartRequirement(rules, nil, next); !restart || reason != "proxy_changed" || last != h.current.Load() {
		t.Fatal("session changed before restart", restart, reason)
	}
	check()
}

func TestProxyHotPublishChecksDetectedProcess(t *testing.T) {
	local := listenUpstreamTest(t)
	p := routing.ProxyServer{ProxySpec: routing.ProxySpec{
		ID: strings.Repeat("a", 24), Name: "local", Protocol: "socks5",
		Address: "127.0.0.1", Port: local.Addr().(*net.TCPAddr).Port,
	}}
	_, h := testHotClient(t, p)
	_, session := h.declared()
	pub := rulepublish.New(t.TempDir(), nil)
	exits := append([]string{"direct", routing.OutboundReject}, h.slots...)
	if _, err := pub.WriteSession(h.network.rules, nil, exits, "auto", nil, "", []routing.ProxyServer{p}, session); err != nil {
		t.Fatal(err)
	}
	// The running TUN keeps the pin even after the listener goes offline.
	owner := proxyListenerName(local.Addr().(*net.TCPAddr).AddrPort())
	local.Close()
	rules := append(h.network.rules, routing.Rule{MatchType: routing.MatchProcess, Value: strings.ToUpper(owner), Outbound: routing.OutboundReject})
	ok := func() error { return nil }
	committed := false
	published, err := pub.Commit(rules, nil, nil, ok, func() error { committed = true; return nil }, p)
	if err == nil || !strings.Contains(err.Error(), rules[1].Value) || published || committed {
		t.Fatal("conflicting process rule was accepted", err, published, committed)
	}
	rules[1].Disabled = true
	if _, err := pub.Commit(rules, nil, nil, ok, ok, p); err != nil {
		t.Fatal("disabled process rule should not conflict", err)
	}
	rules[1].Disabled = false
	rules[1].Outbound = "direct"
	if published, err := pub.Commit(rules, nil, nil, ok, ok, p); err != nil || !published {
		t.Fatal("matching process rule should stay hot", err)
	}
}
