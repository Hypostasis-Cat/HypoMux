//go:build windows

package services

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/proxy"
)

// Run the bundled router with loopback-only SOCKS endpoints.
// No TUN interface, system proxy, external DNS or destination is used.
func TestBundledSingBoxRoutingAndHotReload(t *testing.T) {
	type routeCase struct {
		name            string
		compat          bool
		rules           []routing.Rule
		target, want    string
		defaultOutbound string
		local           config.LocalPolicy
	}
	cases := []routeCase{
		{"ip-domain-plain", false, []routing.Rule{{MatchType: routing.MatchIP, Value: "203.0.113.0/24", Outbound: "nic_wifi", Priority: 2}}, "audit.example:443", "nic_wifi", "", config.LocalPolicy{}},
		{"ip-domain-compat", true, []routing.Rule{{MatchType: routing.MatchIP, Value: "203.0.113.0/24", Outbound: "nic_wifi", Priority: 2}}, "audit.example:443", "nic_wifi", "", config.LocalPolicy{}},
		{"ip-literal-compat", true, []routing.Rule{{MatchType: routing.MatchIP, Value: "203.0.113.0/24", Outbound: "nic_wifi", Priority: 2}}, "203.0.113.7:443", "nic_wifi", "", config.LocalPolicy{}},
		{"subdomain-specific", false, []routing.Rule{{MatchType: routing.MatchDomain, Value: "example.com", Outbound: "nic_wifi"}, {MatchType: routing.MatchDomain, Value: "www.example.com", Outbound: "nic_ethernet"}}, "www.example.com:443", "nic_ethernet", "", config.LocalPolicy{}},
		{"default-legacy", false, nil, "audit.example:443", "aggregation", "", config.LocalPolicy{}},
		{"default-direct", false, nil, "audit.example:443", "direct", "direct", config.LocalPolicy{}},
		{"default-nic", false, nil, "audit.example:443", "nic_wifi", "nic_wifi", config.LocalPolicy{}},
		{"default-reject", false, nil, "audit.example:443", routing.OutboundReject, routing.OutboundReject, config.LocalPolicy{}},
	}
	// Exercise the real process matcher, combined rule sets and rate class.
	// All outbounds below are replaced with local listeners before startup.
	local := config.LocalPolicy{Apps: []config.LocalApp{{Process: filepath.Base(os.Args[0]), Domain: "audit.example", Port: 443, Download: 256}}}
	for _, dest := range []string{"aggregation", "direct", "nic_wifi", routing.OutboundReject} {
		want := dest
		if dest == "aggregation" {
			want = "app-0"
		}
		cases = append(cases, routeCase{
			name: "app-rule-" + dest, local: local, target: "audit.example:443", want: want,
			rules: []routing.Rule{{MatchType: routing.MatchDomain, Value: "audit.example", Outbound: dest}},
		})
		cases = append(cases, routeCase{
			name: "app-default-" + dest, local: local, target: "audit.example:443", want: want, defaultOutbound: dest,
		})
	}
	local.OnlyApps = true
	const remote = "remote_lab"
	process := routing.Rule{MatchType: routing.MatchProcess, Value: filepath.Base(os.Args[0]), Outbound: remote, RemoteTarget: "203.0.113.7:443", Priority: 2}
	domain := routing.Rule{MatchType: routing.MatchDomain, Value: "example.com", Outbound: remote, RemoteTarget: process.RemoteTarget}
	ip := routing.Rule{MatchType: routing.MatchIP, Value: "203.0.113.7/32", Outbound: remote, RemoteTarget: process.RemoteTarget}
	other := process
	other.Value = "unrelated.exe"
	subnet := routing.Rule{MatchType: routing.MatchIP, Value: "203.0.113.0/24", Outbound: "nic_wifi", Priority: 1}
	publicProcess, publicDomain, publicNetwork := process, domain, subnet
	publicNetwork.Outbound = remote
	publicProcess.RemoteTarget, publicDomain.RemoteTarget, publicNetwork.RemoteTarget = routing.PublicTarget, routing.PublicTarget, routing.PublicTarget
	publicOther := publicProcess
	dualProcess, dualDomain, dualNetwork := publicProcess, publicDomain, publicNetwork
	dualProcess.RemoteTarget, dualDomain.RemoteTarget, dualNetwork.RemoteTarget = routing.DualTarget, routing.DualTarget, routing.DualTarget
	dualNetwork.Value = "2001:db8::/64"
	publicOther.Value = "unrelated.exe"
	cases = append(cases,
		routeCase{name: "cloud-default-ipv4", defaultOutbound: remote, target: "audit.example:443", want: remote},
		routeCase{name: "cloud-default-ipv6", defaultOutbound: remote, target: "[2001:db8::7]:443", want: remote},
		routeCase{name: "cloud-default-fakeip", defaultOutbound: remote, target: "www.example.com:443", want: remote},
		routeCase{name: "cloud-default-shared", defaultOutbound: remote, rules: []routing.Rule{dualDomain}, target: "audit.example:443", want: remote},
		routeCase{name: "cloud-default-nic-override", defaultOutbound: remote, rules: []routing.Rule{subnet}, target: "audit.example:443", want: "nic_wifi"},
		routeCase{name: "cloud-default-reject-override", defaultOutbound: remote, rules: []routing.Rule{{MatchType: routing.MatchDomain, Value: "audit.example", Outbound: routing.OutboundReject}}, target: "audit.example:443", want: routing.OutboundReject},
		routeCase{name: "dual-ipv6-process", rules: []routing.Rule{dualProcess}, target: "[2001:db8::7]:443", want: remote},
		routeCase{name: "dual-ipv6-domain", rules: []routing.Rule{dualDomain}, target: "v6.example.com:443", want: remote},
		routeCase{name: "dual-ipv6-cidr", rules: []routing.Rule{dualNetwork}, target: "[2001:db8::7]:443", want: remote},
		routeCase{name: "dual-ipv4-domain", rules: []routing.Rule{dualDomain}, target: "www.example.com:443", want: remote},
		routeCase{name: "dual-unrelated-ipv4", rules: []routing.Rule{dualNetwork}, target: "203.0.113.7:443", want: "aggregation"},
		routeCase{name: "public-process", rules: []routing.Rule{publicProcess, subnet}, target: "audit.example:443", want: remote, compat: true},
		routeCase{name: "public-domain-fakeip", rules: []routing.Rule{publicDomain}, target: "www.example.com:443", want: remote},
		routeCase{name: "public-cidr", rules: []routing.Rule{publicNetwork}, target: "203.0.113.7:443", want: remote},
		routeCase{name: "public-cidr-miss", rules: []routing.Rule{publicNetwork}, target: "192.0.2.22:443", want: "aggregation"},
		routeCase{name: "public-ipv6-block", rules: []routing.Rule{publicProcess}, target: "[2001:db8::7]:443", want: routing.OutboundReject},
		routeCase{name: "public-ipv6-other-process", rules: []routing.Rule{publicOther}, target: "[2001:db8::7]:443", want: "aggregation"},
		routeCase{name: "public-ipv6-domain", rules: []routing.Rule{publicDomain}, target: "v6.example.com:443", want: routing.OutboundReject},
		routeCase{name: "remote-ipv6-domain", rules: []routing.Rule{domain}, target: "v6.example.com:443", want: routing.OutboundReject},
		routeCase{name: "remote-ipv6-unrelated", rules: []routing.Rule{process}, target: "[2001:db8::7]:443", want: "aggregation"},
		routeCase{name: "remote-process", rules: []routing.Rule{process, subnet}, target: "audit.example:443", want: remote, compat: true},
		routeCase{name: "remote-other-target", rules: []routing.Rule{process, subnet}, target: "203.0.113.8:443", want: "nic_wifi"},
		routeCase{name: "remote-other-process", rules: []routing.Rule{other}, target: "203.0.113.7:443", want: "aggregation"},
		routeCase{name: "remote-other-port", rules: []routing.Rule{process}, target: "203.0.113.7:8443", want: routing.OutboundReject},
		routeCase{name: "remote-domain", rules: []routing.Rule{domain}, target: "www.example.com:443", want: remote},
		routeCase{name: "remote-domain-drift", rules: []routing.Rule{domain}, target: "drift.example.com:443", want: routing.OutboundReject},
		routeCase{name: "remote-unrelated-domain", rules: []routing.Rule{domain}, target: "audit.example:443", want: "aggregation"},
		routeCase{name: "remote-priority", rules: []routing.Rule{domain, subnet}, target: "www.example.com:443", want: "nic_wifi"},
		routeCase{name: "remote-shared-listener", rules: []routing.Rule{other, domain, ip}, target: "203.0.113.7:443", want: remote},
	)
	cases = append(cases, routeCase{name: "app-list-direct", local: local, target: "audit.example:443", want: "app-0", defaultOutbound: "direct"})
	orders := [][]string{{routing.MatchProcess, routing.MatchDomain, routing.MatchIP}, {routing.MatchProcess, routing.MatchIP, routing.MatchDomain}, {routing.MatchDomain, routing.MatchProcess, routing.MatchIP}, {routing.MatchDomain, routing.MatchIP, routing.MatchProcess}, {routing.MatchIP, routing.MatchProcess, routing.MatchDomain}, {routing.MatchIP, routing.MatchDomain, routing.MatchProcess}}
	destinations := map[string]string{routing.MatchProcess: "nic_ethernet", routing.MatchDomain: "direct", routing.MatchIP: "nic_wifi"}
	for i, order := range orders {
		for _, compat := range []bool{false, true} {
			rules := routing.WithMatchOrder([]routing.Rule{{MatchType: routing.MatchProcess, Value: filepath.Base(os.Args[0]), Outbound: "nic_ethernet"}, {MatchType: routing.MatchDomain, Value: "audit.example", Outbound: "direct"}, {MatchType: routing.MatchIP, Value: "203.0.113.0/24", Outbound: "nic_wifi"}}, order)
			cases = append(cases, routeCase{name: fmt.Sprintf("order-%d-compat-%v", i, compat), compat: compat, rules: rules, target: "audit.example:443", want: destinations[order[0]]})
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			directory := t.TempDir()
			t.Setenv("HYPOMUX_DATA_DIR", directory)
			compat := compatibilityPlan{}
			if tc.compat {
				compat.ProcessNames = []string{filepath.Base(os.Args[0])}
			}
			opts := tunConfigOptions{DNSPolicy: "auto", DefaultOutbound: tc.defaultOutbound, Local: tc.local}
			pinnedRules := false
			if tc.defaultOutbound == remote {
				opts.RemoteTargets = map[string]string{remote: routing.DualTarget}
				opts.GuardRemoteIPv6 = true
			}
			for _, rule := range tc.rules {
				if rule.Outbound == remote {
					pinnedRules = true
					opts.RemoteTargets = map[string]string{remote: rule.RemoteTarget}
				}
			}
			if opts.RemoteTargets != nil {
				opts.Remote = map[string]engineclient.MultipathProxy{remote: {Address: "127.0.0.1:42351", User: "fixture", Password: "fake-credential-fixture"}}
			}
			executable, path, _, err := writeSingBoxConfigWithOptions(map[string]string{"nic_ethernet": "127.0.0.1:19101", "nic_wifi": "127.0.0.1:19102", "aggregation": "127.0.0.1:19103"}, AdapterView{}, dnsResolveResult{Transport: "udp", Server: "1.1.1.1"}, tc.rules, compat, true, opts)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var document map[string]any
			if err = json.Unmarshal(data, &document); err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			address := listener.Addr().String()
			port := listener.Addr().(*net.TCPAddr).Port
			listener.Close()
			document["inbounds"] = []any{map[string]any{"type": "socks", "tag": "audit", "listen": "127.0.0.1", "listen_port": port}}
			document["dns"] = map[string]any{"servers": []any{map[string]any{"type": "hosts", "tag": "dns-local", "predefined": map[string]any{
				"audit.example": []string{"203.0.113.7"}, "www.example.com": []string{"203.0.113.7"},
				"drift.example.com": []string{"203.0.113.8"}, "v6.example.com": []string{"2001:db8::7"},
			}}}, "final": "dns-local"}
			delete(document, "experimental")
			route := document["route"].(map[string]any)
			route["rules"] = route["rules"].([]any)[3:] // Remove sniff and self-process bypass for this local test client.
			var dnsAddress string
			if tc.name == "public-domain-fakeip" || tc.name == "cloud-default-fakeip" {
				// Exercise real FakeIP allocation and recovery with a hosts-only upstream.
				// The worker only accepts IPv4, including after an intercepted DNS lookup.
				dnsPort := poolTestPort(t)
				dnsAddress = net.JoinHostPort("127.0.0.1", strconv.Itoa(dnsPort))
				document["inbounds"] = append(document["inbounds"].([]any), map[string]any{
					"type": "direct", "tag": "test-dns", "listen": "127.0.0.1", "listen_port": dnsPort,
				})
				addTUNFakeIP(document["dns"].(map[string]any), false)
				route["rules"] = append([]any{map[string]any{"inbound": "test-dns", "action": "hijack-dns"}}, route["rules"].([]any)...)
			}
			observed := make(chan string, 16)
			for _, raw := range document["outbounds"].([]any) {
				entry := raw.(map[string]any)
				tag := entry["tag"].(string)
				endpoint, e := net.Listen("tcp4", "127.0.0.1:0")
				if e != nil {
					t.Fatal(e)
				}
				defer endpoint.Close()
				if tag == remote {
					// Keep the generated credentials and network settings.
					// The Agent guard checks this fixture's real process ID.
					ctx, cancel := context.WithCancel(t.Context())
					routes := &tunRoutes{cancel: cancel, failed: make(chan struct{})}
					defer routes.close()
					p := opts.Remote[remote]
					p.Address = endpoint.Addr().String()
					p.WorkerPID = uint32(os.Getpid())
					guarded, err := routes.guardListener(ctx, ctx, p, ownsRouteConnection)
					if err != nil {
						t.Fatal(err)
					}
					_, port, _ := net.SplitHostPort(guarded.Address)
					entry["server_port"] = json.Number(port)
					go func() {
						expectUDP := dnsAddress != ""
						for {
							c, e := endpoint.Accept()
							if e != nil {
								return
							}
							ok := readPinnedSOCKS(c, p, expectUDP, tc.target == "[2001:db8::7]:443" || tc.target == "v6.example.com:443")
							c.Close()
							if !ok {
								observed <- "invalid-remote-connect"
							} else if !expectUDP {
								observed <- remote
							}
							expectUDP = false
						}
					}()
					continue
				}
				for k := range entry {
					delete(entry, k)
				}
				entry["type"] = "socks"
				entry["tag"] = tag
				entry["server"] = "127.0.0.1"
				entry["server_port"] = endpoint.Addr().(*net.TCPAddr).Port
				entry["version"] = "5"
				go func() {
					for {
						c, e := endpoint.Accept()
						if e != nil {
							return
						}
						observed <- tag
						c.Close()
					}
				}()
			}
			logPath := filepath.Join(directory, "router.log")
			document["log"] = map[string]any{"level": "debug", "output": logPath, "disabled": false}
			data, err = json.MarshalIndent(document, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, executable, "run", "-c", path)
			if err = command.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				_ = command.Wait()
				if t.Failed() {
					logs, _ := os.ReadFile(logPath)
					t.Log(string(logs))
				}
			}()
			ready := false
			for i := 0; i < 100; i++ {
				c, e := net.DialTimeout("tcp", address, 50*time.Millisecond)
				if e == nil {
					c.Close()
					ready = true
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
			if !ready {
				t.Fatal("router did not start")
			}
			if dnsAddress != "" {
				conn, err := net.Dial("udp4", dnsAddress)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				answer := queryPoolDNS(t, conn, "www.example.com.", dnsmessage.TypeA)
				if len(answer.Answers) != 1 {
					t.Fatalf("missing FakeIP: %+v", answer)
				}
				a, ok := answer.Answers[0].Body.(*dnsmessage.AResource)
				if !ok || !isConnectivityFakeIP(net.IP(a.A[:])) {
					t.Fatalf("not a FakeIP response: %+v", answer)
				}
				tc.target = net.JoinHostPort(net.IP(a.A[:]).String(), "443")
				checkPublicUDP(t, address, a.A)
			}
			dialer, err := proxy.SOCKS5("tcp", address, nil, &net.Dialer{Timeout: 3 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			assertRoute := func(want string, reloading bool) {
				t.Helper()
				deadline := time.Now().Add(3 * time.Second)
				for {
					conn, dialErr := dialer.(proxy.ContextDialer).DialContext(ctx, "tcp", tc.target)
					if conn != nil {
						conn.Close()
					}
					if want == routing.OutboundReject {
						if dialErr == nil {
							t.Fatal("global reject allowed unmatched traffic")
						}
						select {
						case got := <-observed:
							if !reloading || !time.Now().Before(deadline) {
								t.Fatalf("global reject reached outbound %s", got)
							}
							time.Sleep(25 * time.Millisecond)
							continue
						case <-time.After(100 * time.Millisecond):
							return
						}
					}
					select {
					case got := <-observed:
						if got == want {
							return
						}
						if !reloading || !time.Now().Before(deadline) {
							t.Fatalf("target=%s selected=%s want=%s (dial=%v)", tc.target, got, want, dialErr)
						}
					case <-time.After(time.Second):
						if !reloading || !time.Now().Before(deadline) {
							t.Fatalf("no outbound: %v", dialErr)
						}
					}
					// File watching is asynchronous: wait for the new generation
					// to affect a fresh connection, without assuming a fixed delay.
					time.Sleep(25 * time.Millisecond)
				}
			}
			assertRoute(tc.want, false)
			if !pinnedRules && tc.target == "audit.example:443" && (tc.defaultOutbound != "" || tc.name == "default-legacy") {
				if err := refreshRules([]routing.Rule{{MatchType: routing.MatchDomain, Value: "audit.example", Outbound: "direct"}}, nil); err != nil {
					t.Fatal(err)
				}
				assertRoute("direct", true)
			}
			if tc.name == "subdomain-specific" {
				childDisabled := append([]routing.Rule(nil), tc.rules...)
				childDisabled[1].Disabled = true
				if err := refreshRules(childDisabled, nil); err != nil {
					t.Fatal(err)
				}
				assertRoute("nic_wifi", true)
				if err := refreshRules(tc.rules, nil); err != nil {
					t.Fatal(err)
				}
				assertRoute("nic_ethernet", true)
			}
			disabled := append([]routing.Rule(nil), tc.rules...)
			for i := range disabled {
				disabled[i].Disabled = true
			}
			if err := refreshRules(disabled, nil); err != nil {
				t.Fatal(err)
			}
			if pinnedRules {
				// Removing an exit requires a new listener generation. Its old
				// scope must remain active up to a complete TUN restart.
				assertRoute(tc.want, false)
				return
			}
			wantDisabled, _ := config.NormalizeDefaultOutbound(tc.defaultOutbound)
			if len(tc.local.Apps) > 0 && (tc.local.OnlyApps || wantDisabled == "aggregation") {
				wantDisabled = "app-0"
			}
			if tc.compat {
				wantDisabled = "system-direct"
			}
			assertRoute(wantDisabled, true)
		})
	}
}

// Read the exact SOCKS message the Core would receive. A destination
// encoded as a domain would fail the fixed-address worker's checks even
// if sing-box appeared to have picked the right outbound.
func readPinnedSOCKS(c net.Conn, p engineclient.MultipathProxy, udp, ipv6 bool) bool {
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	read := func(n int) []byte {
		data := make([]byte, n)
		if _, err := io.ReadFull(c, data); err != nil {
			return nil
		}
		return data
	}
	head := read(2)
	if len(head) != 2 || head[0] != 5 || !bytes.Contains(read(int(head[1])), []byte{2}) {
		return false
	}
	if _, err := c.Write([]byte{5, 2}); err != nil {
		return false
	}
	auth := append([]byte{1, byte(len(p.User))}, p.User...)
	auth = append(auth, byte(len(p.Password)))
	auth = append(auth, p.Password...)
	if !bytes.Equal(read(len(auth)), auth) {
		return false
	}
	if _, err := c.Write([]byte{1, 0}); err != nil {
		return false
	}
	if ipv6 && !udp {
		want := append([]byte{5, 1, 0, 4}, net.ParseIP("2001:db8::7").To16()...)
		return bytes.Equal(read(22), append(want, 1, 187))
	}
	request := read(10)
	if !udp {
		return bytes.Equal(request, []byte{5, 1, 0, 1, 203, 0, 113, 7, 1, 187})
	}
	if !bytes.Equal(request, []byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}) {
		return false
	}
	// Report success only for a SOCKS5 UDP packet carrying the resolved
	// IPv4 target and original port, never the synthetic IP or a host name.
	relay, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return false
	}
	defer relay.Close()
	_ = relay.SetDeadline(time.Now().Add(2 * time.Second))
	reply := binary.BigEndian.AppendUint16([]byte{5, 0, 0, 1, 127, 0, 0, 1}, uint16(relay.LocalAddr().(*net.UDPAddr).Port))
	if _, err := c.Write(reply); err != nil {
		return false
	}
	var buf [128]byte
	n, peer, err := relay.ReadFrom(buf[:])
	if err != nil || !bytes.Equal(buf[:n], []byte{0, 0, 0, 1, 203, 0, 113, 7, 0x20, 0xfb, 42}) {
		return false
	}
	_, err = relay.WriteTo(buf[:n], peer)
	// Keep the association alive until sing-box closes its control stream.
	_, _ = io.Copy(io.Discard, c)
	return err == nil
}

func checkPublicUDP(t *testing.T, address string, ip [4]byte) {
	t.Helper()
	ctrl, err := net.DialTimeout("tcp4", address, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	_ = ctrl.SetDeadline(time.Now().Add(3 * time.Second))
	exchange := func(request []byte, size int) []byte {
		t.Helper()
		if _, err := ctrl.Write(request); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(ctrl, b); err != nil || b[0] != 5 || b[1] != 0 {
			t.Fatalf("failed SOCKS UDP association: %v %v", b, err)
		}
		return b
	}
	exchange([]byte{5, 1, 0}, 2)
	b := exchange([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}, 10)
	peer := &net.UDPAddr{IP: net.IP(b[4:8]), Port: int(binary.BigEndian.Uint16(b[8:]))}
	if b[3] != 1 || !peer.IP.IsLoopback() {
		t.Fatal("unexpected SOCKS relay address")
	}
	client, err := net.DialUDP("udp4", nil, peer)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	packet := []byte{0, 0, 0, 1, ip[0], ip[1], ip[2], ip[3], 0x20, 0xfb, 42}
	if _, err := client.Write(packet); err != nil {
		t.Fatal(err)
	}
	var buf [128]byte
	n, err := client.Read(buf[:])
	if err != nil || !bytes.Equal(buf[:n], packet) {
		t.Fatalf("lost datagram or synthetic source IP %v: %v", buf[:n], err)
	}
}
