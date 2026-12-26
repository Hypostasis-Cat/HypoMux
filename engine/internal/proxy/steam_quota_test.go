package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/dns"
)

// Each test invokes two stages explicitly to model both a new discovery
// and an already-observed download. No public DNS or real CDN is contacted.
func TestSteamOptionalProbesRespectLinkQuota(t *testing.T) {
	for _, mode := range []string{"open", "day", "month", "both", "mid", "rollover"} {
		t.Run(mode, func(t *testing.T) {
			exhausted := LinkRule{Role: "always", Daily: 1, DayBytes: 1 << 20}
			links := map[string]LinkRule{"b": exhausted}
			switch mode {
			case "open":
				links = nil
			case "month":
				links["b"] = LinkRule{Role: "always", Daily: 12, Monthly: 1, MonthBytes: 1 << 20}
			case "both":
				links["a"] = exhausted
			case "mid":
				links["b"] = LinkRule{Role: "always", Daily: 1}
			}
			s, err := New(Config{SteamCDNEnabled: true, Local: LocalPolicy{Links: links}, Adapters: []Adapter{{Name: "a", SourceIP: "127.0.0.1"}, {Name: "b", SourceIP: "127.0.0.2"}}, DNS: dns.Config{Policy: dns.PolicyOff}})
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			s.ctx = ctx
			s.cdn = newSteamCDN(ctx, true)
			defer s.cdn.cancel()
			const other = "5.6.7.8"
			s.cdn.observed[cdnKey{"a", testSteamHost, "443", other}] = time.Now().Add(time.Minute)
			var lookup, tlsDial, verify, speed [2]atomic.Int32
			resolver, err := dns.New(ctx, s.config.DNS, func(_ context.Context, network, _ string, binding dns.Binding) (net.Conn, error) {
				i := 0
				if binding.Name == "b" {
					i = 1
				} else if binding.Name != "a" {
					t.Error("unknown DNS binding")
				}
				lookup[i].Add(1)
				a, b := net.Pipe()
				go answerDNSAOnce(b, network, net.ParseIP("1.2.3.4").To4())
				return a, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			var servers [2]*httptest.Server
			for i := range servers {
				servers[i] = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					size := 4096
					switch r.Header.Get("Range") {
					case "bytes=0-4095":
						verify[i].Add(1)
						// A different established transfer consumes the last
						// allowance while the prefix is still being verified.
						if mode == "mid" && i == 1 {
							s.registry.adapters["b"].bytesDown.Add(1 << 20)
						}
					case "bytes=0-262143":
						speed[i].Add(1)
						size = steamSpeedProbeSize
					default:
						t.Error("unknown range")
						return
					}
					w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/1048576", size-1))
					w.Header().Set("Content-Length", fmt.Sprint(size))
					w.WriteHeader(206)
					_, _ = w.Write(bytes.Repeat([]byte{'x'}, size))
				}))
				defer servers[i].Close()
			}
			s.dialTCP = func(ctx context.Context, d *net.Dialer, target string) (net.Conn, error) {
				i := 0
				switch d.LocalAddr.String() {
				case "127.0.0.1:0":
				case "127.0.0.2:0":
					i = 1
				default:
					t.Error("unexpected binding")
					return nil, io.EOF
				}
				switch target {
				case "1.2.3.4:443", other + ":443":
					tlsDial[i].Add(1)
					return nil, io.EOF // count attempted validations, no TLS traffic
				case other + ":80":
					return (&net.Dialer{}).DialContext(ctx, "tcp", servers[i].Listener.Addr().String())
				}
				t.Error("unexpected target", target)
				return nil, io.EOF
			}
			s.probeSteamCandidates(ctx, s.cdn.generation, testSteamHost, "443", "", resolver)
			if mode == "rollover" {
				l := s.scheduler.links["b"]
				l.mu.Lock()
				l.day--
				l.mu.Unlock()
			}
			for _, a := range s.config.Adapters {
				s.validateObservedSteam(ctx, s.cdn.probeScopeLocked(), a, testSteamHost, "1.2.3.4", testSteamChunk,
					bytes.Repeat([]byte{'x'}, 4096), 1<<20, []cdnCandidate{{other, time.Now().Add(time.Minute)}})
			}
			if mode != "both" && (lookup[0].Load() != 1 || tlsDial[0].Load() != 2 || verify[0].Load() != 1 || speed[0].Load() != 1) {
				t.Fatal("lost unrestricted link")
			}
			if s.cdn.snapshot().SpeedProbeBytes != int(speed[0].Load()+speed[1].Load())*(steamSpeedProbeSize+1) {
				t.Fatal("speed budget mismatch")
			}
			want := [4]int32{1, 2, 1, 1}
			switch mode {
			case "both", "month", "day":
				want = [4]int32{}
			case "mid":
				want[3] = 0
			case "rollover":
				want[0], want[1] = 0, 0
			}
			got := [4]int32{lookup[1].Load(), tlsDial[1].Load(), verify[1].Load(), speed[1].Load()}
			if got != want || mode == "both" && lookup[0].Load()+tlsDial[0].Load()+verify[0].Load()+speed[0].Load() != 0 {
				t.Fatalf("DNS, TLS, verification and speed calls = %v, want %v", got, want)
			}
		})
	}
}

func TestSteamPacedAppIsExcludedFromNodeLearning(t *testing.T) {
	s, err := New(Config{SteamCDNEnabled: true, Adapters: []Adapter{{Name: "a", SourceIP: "127.0.0.1"}},
		Local: LocalPolicy{Limits: map[string]AppLimit{"app-0": {Download: 128}}}})
	if err != nil {
		t.Fatal(err)
	}
	c, _, base, _ := evaluationFixture(t)
	s.ctx, s.cdn = t.Context(), c
	up, peer := net.Pipe()
	defer up.Close()
	defer peer.Close()
	original := cdnRemoteConn{up, base.ip + ":80"}
	// A SOCKS request can name the CDN directly, without IP-based sniffing.
	session := &connection{channel: ChannelAggregation, limit: s.limits["app-0"], startedAt: time.Now()}
	s.dialTCP = func(context.Context, *net.Dialer, string) (net.Conn, error) {
		t.Fatal("attempted a node trial for a paced application")
		return nil, net.ErrClosed
	}
	got := s.prepareSteamCDN(session, original, s.config.Adapters[0], base.domain, base.port, testSteamChunk)
	if got != original || session.cdnKey.domain != "" || c.recognized != 0 {
		t.Fatal("application ceiling can still train node scores")
	}
}

func TestSteamReplacementRechecksLinkQuota(t *testing.T) {
	for _, mode := range []string{"available", "before", "during", "switched-back"} {
		t.Run(mode, func(t *testing.T) {
			config := Config{SteamCDNEnabled: true, Adapters: []Adapter{{Name: "a", SourceIP: "127.0.0.1"}},
				Local: LocalPolicy{Links: map[string]LinkRule{"a": {Role: "always", Daily: 1}}}}
			s, err := New(config)
			if err != nil {
				t.Fatal(err)
			}
			c, k, base, _ := evaluationFixture(t)
			s.ctx, s.cdn = t.Context(), c
			up, other := net.Pipe()
			defer up.Close()
			defer other.Close()
			original := cdnRemoteConn{up, base.ip + ":80"}
			alt, remote := net.Pipe()
			defer alt.Close()
			defer remote.Close()
			client, peer := net.Pipe()
			defer client.Close()
			defer peer.Close()
			session := s.registry.Begin("socks5", ChannelAggregation, client)
			defer s.registry.Finish(session)
			s.registry.Attach(session, original, base.ip+":80", s.config.Adapters[0])
			if mode == "before" {
				s.registry.adapters["a"].bytesUp.Add(1 << 20)
			}
			if mode == "switched-back" {
				c.updateRegion(SteamRegionHint{StartedAt: c.startedAt, Cell: 33})
			}
			dials := 0
			s.dialTCP = func(context.Context, *net.Dialer, string) (net.Conn, error) {
				dials++
				if mode == "switched-back" {
					for _, cell := range []uint16{170, 33} {
						c.updateRegion(SteamRegionHint{StartedAt: c.startedAt, Cell: cell, Since: session.startedAt.Add(-time.Minute)})
					}
				}
				if mode == "during" {
					s.registry.adapters["a"].bytesDown.Add(1 << 20)
				}
				return cdnRemoteConn{alt, k.ip + ":80"}, nil
			}
			got := s.prepareSteamCDN(session, original, s.config.Adapters[0], testSteamHost, "80", testSteamChunk)
			retained := got == original
			if session.cdnTrial == retained || retained && (session.cdnKey != base || other.SetDeadline(time.Now().Add(time.Second)) != nil) {
				t.Fatal("inconsistent original connection state")
			}
			if retained && c.traffic[k] != nil && c.traffic[k].trials != 0 {
				t.Fatal("leaked trial slot")
			}
			if retained && dials > 0 && remote.SetDeadline(time.Now().Add(time.Second)) == nil {
				t.Fatal("leaked alternate socket")
			}
			if (dials == 0) != (mode == "before") || retained != (mode != "available") || (c.replacements == 1) != !retained {
				t.Fatal("unexpected trial", dials, retained, c.replacements)
			}
		})
	}
}
