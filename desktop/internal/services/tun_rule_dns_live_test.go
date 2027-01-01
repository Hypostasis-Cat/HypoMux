package services

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/proxy"
)

type ruleDNSQueryLog struct {
	mu      sync.Mutex
	queries []dnsmessage.Question
}

func (l *ruleDNSQueryLog) record(question dnsmessage.Question) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.queries = append(l.queries, question)
}

func (l *ruleDNSQueryLog) snapshot() []dnsmessage.Question {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]dnsmessage.Question(nil), l.queries...)
}

func startRuleDNSServer(t *testing.T, answer func(dnsmessage.Question) (dnsmessage.RCode, []dnsmessage.Resource)) (string, *ruleDNSQueryLog) {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	log := &ruleDNSQueryLog{}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, remote, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			var query dnsmessage.Message
			if query.Unpack(buf[:n]) != nil || len(query.Questions) != 1 {
				continue
			}
			question := query.Questions[0]
			log.record(question)
			rcode, answers := answer(question)
			response := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: query.ID, Response: true, RecursionAvailable: true, RCode: rcode},
				Questions: query.Questions,
				Answers:   answers,
			}
			wire, err := response.Pack()
			if err != nil {
				continue
			}
			_, _ = conn.WriteTo(wire, remote)
		}
	}()
	return conn.LocalAddr().String(), log
}

func ruleDNSAnswerA(question dnsmessage.Question) (dnsmessage.RCode, []dnsmessage.Resource) {
	if question.Type != dnsmessage.TypeA {
		return dnsmessage.RCodeSuccess, nil
	}
	return dnsmessage.RCodeSuccess, []dnsmessage.Resource{{
		Header: dnsmessage.ResourceHeader{Name: question.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 30},
		Body:   &dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}},
	}}
}

type ruleDNSRouter struct {
	address  string
	observed chan struct{}
}

func ruleDNSTestPort(t *testing.T) int {
	t.Helper()
	for range 20 {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		packet, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		listener.Close()
		if err == nil {
			packet.Close()
			return port
		}
	}
	t.Fatal("no loopback port is bindable for both TCP and UDP")
	return 0
}

func startRuleDNSRouter(t *testing.T, rules []routing.Rule) ruleDNSRouter {
	t.Helper()
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	executable := strings.TrimSpace(os.Getenv("HYPOMUX_TEST_SING_BOX"))
	if executable == "" {
		if runtime.GOOS != "windows" {
			t.Skip("set HYPOMUX_TEST_SING_BOX to a sing-box binary for the live rule DNS loopback test")
		}
		resolved, err := resolveRuntimeAsset("sing-box.exe")
		if err != nil {
			t.Fatal(err)
		}
		executable = resolved
	}
	_, configPath, _, err := writeSingBoxConfigWithOptions(
		map[string]string{"aggregation": "127.0.0.1:19103", "direct": "127.0.0.1:19104"},
		AdapterView{Address: "127.0.0.1"},
		dnsResolveResult{},
		rules,
		normalizedCompatibilityPlan(nil, nil),
		true,
		tunConfigOptions{DNSPolicy: "system", IPv6Available: true, Executable: executable},
	)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	outbound, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { outbound.Close() })
	observed := make(chan struct{}, 8)
	go func() {
		for {
			conn, err := outbound.Accept()
			if err != nil {
				return
			}
			select {
			case observed <- struct{}{}:
			default:
			}
			conn.Close()
		}
	}()
	socksPort := ruleDNSTestPort(t)
	document["inbounds"] = []any{map[string]any{
		"type": "socks", "tag": "audit", "listen": "127.0.0.1", "listen_port": socksPort,
	}}
	outboundPort := outbound.Addr().(*net.TCPAddr).Port
	outbounds, ok := document["outbounds"].([]any)
	if !ok {
		t.Fatal("generated config has no outbounds")
	}
	for i, raw := range outbounds {
		entry, ok := raw.(map[string]any)
		if !ok || entry["tag"] != "direct" {
			continue
		}
		outbounds[i] = map[string]any{
			"type": "socks", "tag": "direct", "server": "127.0.0.1",
			"server_port": outboundPort, "version": "5",
		}
	}
	document["outbounds"] = outbounds
	delete(document, "experimental")
	logPath := filepath.Join(filepath.Dir(configPath), "rule-dns-router.log")
	document["log"] = map[string]any{"level": "debug", "output": logPath, "timestamp": true}
	route := document["route"].(map[string]any)
	route["final"] = "direct"
	route["rules"] = route["rules"].([]any)[3:]
	patched, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, patched, 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(executable, "check", "--disable-color", "-c", configPath).CombinedOutput(); err != nil {
		t.Fatalf("sing-box check failed: %v\n%s\n%s", err, output, patched)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	command := exec.CommandContext(ctx, executable, "run", "--disable-color", "-c", configPath)
	if err := command.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = command.Wait()
		if t.Failed() {
			logs, _ := os.ReadFile(logPath)
			t.Log(string(logs))
		}
	})
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(socksPort))
	deadline := time.Now().Add(3 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp4", address, 50*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sing-box did not listen")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return ruleDNSRouter{address: address, observed: observed}
}

func dialRuleDNSTarget(t *testing.T, router ruleDNSRouter, target string) {
	t.Helper()
	dialer, err := proxy.SOCKS5("tcp", router.address, nil, &net.Dialer{Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := dialer.(proxy.ContextDialer).DialContext(context.Background(), "tcp", target)
	if conn != nil {
		conn.Close()
	}
}

func waitForRuleDNSQueries(t *testing.T, log *ruleDNSQueryLog, want int) []dnsmessage.Question {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		queries := log.snapshot()
		if len(queries) >= want {
			return queries
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected at least %d DNS queries, got %v", want, queries)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestRuleDNSLiveOnlyQueriesHighestPriorityServer(t *testing.T) {
	parentAddress, parentLog := startRuleDNSServer(t, func(dnsmessage.Question) (dnsmessage.RCode, []dnsmessage.Resource) {
		return dnsmessage.RCodeNameError, nil
	})
	childAddress, childLog := startRuleDNSServer(t, ruleDNSAnswerA)
	rules, err := routing.NormalizeStrict([]routing.Rule{
		{MatchType: routing.MatchDomain, Value: "review.test", Outbound: "direct", DNSServer: parentAddress, DNSQueryType: "A"},
		{MatchType: routing.MatchDomain, Value: "dev.review.test", Outbound: "direct", DNSServer: childAddress, DNSQueryType: "A"},
	})
	if err != nil {
		t.Fatal(err)
	}
	router := startRuleDNSRouter(t, rules)
	dialRuleDNSTarget(t, router, "dev.review.test:80")
	waitForRuleDNSQueries(t, childLog, 1)
	select {
	case <-router.observed:
	case <-time.After(3 * time.Second):
		t.Fatal("child domain was not routed after resolution")
	}
	time.Sleep(150 * time.Millisecond)
	if queries := parentLog.snapshot(); len(queries) != 0 {
		t.Fatalf("lower-priority parent DNS was queried: %v", queries)
	}
}

func TestRuleDNSLiveQueryTypeOnlySendsSelectedFamily(t *testing.T) {
	for _, tc := range []struct {
		name      string
		queryType string
		want      dnsmessage.Type
	}{
		{"A", "A", dnsmessage.TypeA},
		{"AAAA", "AAAA", dnsmessage.TypeAAAA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address, log := startRuleDNSServer(t, ruleDNSAnswerA)
			rules, err := routing.NormalizeStrict([]routing.Rule{{
				MatchType: routing.MatchDomain, Value: "family.test", Outbound: "direct",
				DNSServer: address, DNSQueryType: tc.queryType,
			}})
			if err != nil {
				t.Fatal(err)
			}
			router := startRuleDNSRouter(t, rules)
			dialRuleDNSTarget(t, router, "family.test:80")
			queries := waitForRuleDNSQueries(t, log, 1)
			time.Sleep(150 * time.Millisecond)
			for _, query := range log.snapshot() {
				if query.Type != tc.want {
					t.Fatalf("query type = %v, want %v (queries=%v)", query.Type, tc.want, queries)
				}
			}
		})
	}
}

func TestRuleDNSLiveProcessAndDomainOverlap(t *testing.T) {
	for _, tc := range []struct {
		name        string
		domainPri   int
		wantProcess bool
	}{
		{"process-higher", 0, true},
		{"domain-higher", 10, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			processAddress, processLog := startRuleDNSServer(t, ruleDNSAnswerA)
			domainAddress, domainLog := startRuleDNSServer(t, ruleDNSAnswerA)
			rules, err := routing.NormalizeStrict([]routing.Rule{
				{MatchType: routing.MatchProcess, Value: filepath.Base(os.Args[0]), Outbound: "direct", DNSServer: processAddress, DNSQueryType: "A"},
				{MatchType: routing.MatchDomain, Value: "overlap.test", Outbound: "direct", DNSServer: domainAddress, DNSQueryType: "A", Priority: tc.domainPri},
			})
			if err != nil {
				t.Fatal(err)
			}
			router := startRuleDNSRouter(t, rules)
			dialRuleDNSTarget(t, router, "overlap.test:80")
			wantLog, otherLog := processLog, domainLog
			if !tc.wantProcess {
				wantLog, otherLog = domainLog, processLog
			}
			waitForRuleDNSQueries(t, wantLog, 1)
			select {
			case <-router.observed:
			case <-time.After(3 * time.Second):
				t.Fatal("overlapping destination was not routed")
			}
			time.Sleep(150 * time.Millisecond)
			if queries := otherLog.snapshot(); len(queries) != 0 {
				t.Fatalf("lower-priority DNS was queried: %v", queries)
			}
		})
	}
}
