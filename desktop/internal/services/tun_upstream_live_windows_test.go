//go:build windows

package services

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/usersecret"
	"golang.org/x/net/proxy"
)

// Exercise generated rules and outbounds with real sockets. Replace the
// privileged TUN input and the LAN address only for the isolated fixture.
func TestUpstreamLiveForwardAndDisconnect(t *testing.T) {
	for _, protocol := range []string{"socks5", "http"} {
		t.Run(protocol, func(t *testing.T) {
			t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
			serve := func(l net.Listener, handle func(net.Conn)) *atomic.Int32 {
				count := new(atomic.Int32)
				go func() {
					for {
						c, e := l.Accept()
						if e != nil {
							return
						}
						count.Add(1)
						go handle(c)
					}
				}()
				return count
			}
			var direct atomic.Int32
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { direct.Add(1); io.WriteString(w, "from target") }))
			defer target.Close()
			upstream, transport := listenUpstreamTest(t), listenUpstreamTest(t)
			channelCalls := serve(transport, serveTestSOCKS5)
			p := routing.ProxyServer{ProxySpec: routing.ProxySpec{ID: strings.Repeat("d", 24), Name: "fixture", Protocol: protocol, Address: "127.0.0.1", Port: upstream.Addr().(*net.TCPAddr).Port}}
			var proxyCalls *atomic.Int32
			if protocol == "socks5" {
				p.Process = "services.test.exe"
				if owner := proxyListenerName(upstream.Addr().(*net.TCPAddr).AddrPort()); owner != "" {
					p.Process = strings.ToLower(owner)
				}
				proxyCalls = serve(upstream, serveTestSOCKS5)
			} else {
				p.Address = "192.168.1.10"
				p.Username = "user"
				var err error
				p.PasswordBlob, err = usersecret.Seal(p.ProxySpec, "pass")
				if err != nil {
					t.Fatal(err)
				}
				proxyCalls = new(atomic.Int32)
				handler := &http.Server{ReadHeaderTimeout: 3 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != "CONNECT" || r.Host != target.Listener.Addr().String() || r.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwYXNz" {
						w.WriteHeader(407)
						return
					}
					proxyCalls.Add(1)
					c, buf, err := w.(http.Hijacker).Hijack()
					if err != nil {
						return
					}
					defer c.Close()
					c.SetDeadline(time.Now().Add(3 * time.Second))
					io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
					if _, err = http.ReadRequest(buf.Reader); err == nil {
						io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 11\r\nConnection: close\r\n\r\nfrom target")
					}
				})}
				go handler.Serve(upstream)
				defer handler.Close()
			}
			entry := startUpstreamRouter(t, p, upstreamTestRoute{via: "nic_a", transport: transport.Addr().String(), hot: rulepublish.New(t.TempDir(), nil)})
			d, err := proxy.SOCKS5("tcp", entry, nil, &net.Dialer{Timeout: 3 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: d.(proxy.ContextDialer).DialContext}}
			response, err := client.Get(target.URL)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil || string(body) != "from target" || proxyCalls.Load() != 1 || (protocol == "http" && channelCalls.Load() != 1) || (protocol == "socks5" && channelCalls.Load() != 0) {
				t.Fatalf("wrong path, proxy %d, channel %d: %v", proxyCalls.Load(), channelCalls.Load(), err)
			}
			before := direct.Load()
			upstream.Close()
			if response, err = client.Get(target.URL); err == nil {
				response.Body.Close()
				t.Fatal("unexpected success with proxy offline")
			}
			if direct.Load() != before {
				t.Fatal("proxy outage fell through to direct")
			}
		})
	}
}

func listenUpstreamTest(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

type upstreamTestRoute struct {
	via, transport string
	udpTarget      int
	match          string
	hot            *rulepublish.Publisher
	asDefault      bool
	observe        *tunRuntime
}

// Use an unprivileged loopback input instead of TUN. For datagrams, the
// direct inbound forwards to the test destination with the real IP rules.
func startUpstreamRouter(t *testing.T, p routing.ProxyServer, test upstreamTestRoute) string {
	t.Helper()
	tag := "proxy_" + p.ID + "_" + test.via
	opts := tunConfigOptions{DNSPolicy: "system", IPv4Address: "172.23.101.1/30", Proxies: []routing.ProxyServer{p}, DefaultOutbound: "direct"}
	// Like the production TUN, bind system-direct to a concrete source.
	opts.SystemDirectAdapter = &AdapterView{Address: "127.0.0.2"}
	channels := map[string]string{"aggregation": startTestSOCKS5(t)}
	if test.transport != "" {
		channels["nic_a"] = test.transport
	}
	if test.via == "aggregation" {
		// The pool fixture only accepts CONNECT. UDP must use the pinned member.
		opts.ProxyUDPDetours = map[string]string{tag: "nic_a"}
	}
	rule := routing.Rule{MatchType: routing.MatchIP, Value: "127.0.0.1/32", Outbound: tag}
	switch test.match {
	case routing.MatchProcess:
		rule.MatchType, rule.Value = test.match, filepath.Base(os.Args[0])
	case routing.MatchDomain:
		// No DNS query in this fixture. Only sniffing the QUIC ClientHello
		// can match the name and send the connection through the relay.
		rule.MatchType, rule.Value = test.match, "example.com"
	}
	rules := []routing.Rule{rule}
	if test.asDefault {
		opts.DefaultOutbound, opts.GuardRemoteIPv6 = tag, true
		rules = nil
	}
	if test.hot != nil {
		lease := &tunRoutes{cancel: func() {}, failed: make(chan struct{})}
		t.Cleanup(lease.close)
		n := networkPlan{rules: rules}
		if test.asDefault {
			n.defaultProxy = tag
		}
		if test.observe != nil {
			test.observe.routes = lease
		}
		if test.via == "aggregation" {
			n.Channels = []networkplan.Channel{{Name: "aggregation", Adapters: []string{"A", "B"}}}
			n.bindings = []AdapterView{{ID: "a", Name: "A", Address: "127.0.0.2", IfIndex: 99991}}
		}
		h, err := startLiveProxies(lease, n, opts.Proxies, channels, *opts.SystemDirectAdapter)
		if err != nil {
			t.Fatal(err)
		}
		for k, client := range h.current.Load().clients {
			client.spec.Address = "127.0.0.1"
			h.current.Load().clients[k] = client
		}
		opts.liveProxies = h
		opts.Rules = &tunRulePlan{publisher: test.hot}
	}
	exe, path, clash, err := writeSingBoxConfigWithOptions(channels, AdapterView{}, dnsResolveResult{}, rules, compatibilityPlan{}, true, opts)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err = json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if test.observe == nil {
		delete(doc, "experimental")
	} else {
		checkSingBoxConfig(t, exe, path)
		test.observe.clash = clash
		delete(doc["experimental"].(map[string]any), "cache_file")
	}
	route := doc["route"].(map[string]any)
	// The client runs in the desktop test executable. Remove the
	// self-bypass and local proxy process pin, retaining compiled rules.
	var userRules []any
	for _, raw := range route["rules"].([]any) {
		r := raw.(map[string]any)
		if r["process_name"] == nil && r["process_path"] == nil {
			userRules = append(userRules, r)
		}
	}
	route["rules"] = userRules
	route["find_process"] = test.match == routing.MatchProcess || test.observe != nil
	for _, raw := range doc["outbounds"].([]any) {
		obj := raw.(map[string]any)
		if obj["tag"] == tag || obj["tag"] == "udp-"+tag {
			obj["server"] = "127.0.0.1"
		}
	}
	return startUpstreamRouterBox(t, listenUpstreamTest(t), exe, path, doc, test.udpTarget)
}

func startUpstreamRouterBox(t *testing.T, probe net.Listener, exe, path string, doc map[string]any, udpTarget int) string {
	t.Helper()
	entry := probe.Addr().String()
	var udp *net.UDPConn
	var inputs []any
	if udpTarget != 0 {
		// Windows can reserve or occupy a UDP port independently of TCP.
		// Let the UDP stack choose the port used by the datagram client.
		var err error
		udp, err = net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		defer udp.Close()
		entry = udp.LocalAddr().String()
		inputs = append(inputs, map[string]any{
			"type": "direct", "network": "udp", "listen": "127.0.0.1", "listen_port": udp.LocalAddr().(*net.UDPAddr).Port,
			"override_address": "127.0.0.1", "override_port": udpTarget,
		})
	}
	// Bind the SOCKS readiness probe last so TCP cannot report success
	// before the UDP forwarder starts. Never probe the forwarder itself.
	doc["inbounds"] = append(inputs, map[string]any{
		"type": "socks", "listen": "127.0.0.1", "listen_port": probe.Addr().(*net.TCPAddr).Port,
	})
	startUpstreamBox(t, probe, udp, exe, path, doc)
	return entry
}

func startUpstreamBox(t *testing.T, probe net.Listener, udp *net.UDPConn, exe, path string, doc map[string]any) {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, exe, "run", "-c", path)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	// Hold the reservations through config generation until process handoff.
	probe.Close()
	if udp != nil {
		udp.Close()
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		cmd.Wait()
		if t.Failed() {
			t.Log(logs.String())
		}
	})
	until := time.Now().Add(4 * time.Second)
	for {
		c, err := net.DialTimeout("tcp4", probe.Addr().String(), 100*time.Millisecond)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(until) {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Millisecond)
	}
}
