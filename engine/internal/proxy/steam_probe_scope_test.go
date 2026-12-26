package proxy

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// All requests, including those for the fixture's public-looking IPs, go to
// a loopback listener. Change the source list after the request reached HTTP,
// before the speed sample can be committed. One trial follows each response.
func TestSteamProbeSourceListLifetime(t *testing.T) {
	for _, mode := range []string{"switch", "return", "same", "mismatch", "batch", "during-dns", "during-prefix"} {
		t.Run(mode, func(t *testing.T) {
			const oldIP, newIP = "5.6.7.8", "5.6.7.9"
			s, err := New(Config{SteamCDNEnabled: true, Adapters: []Adapter{{Name: "a", SourceIP: "127.0.0.1"}}})
			if err != nil {
				t.Fatal(err)
			}
			s.cdn = newSteamCDN(context.Background(), true)
			c := s.cdn
			defer c.cancel()
			seedCDN(c, "a", "80", oldIP)
			seedCDN(c, "a", "80", newIP)
			at := time.Now().Truncate(time.Second)
			hint := func(cell uint16, stamp time.Time) {
				c.updateRegion(SteamRegionHint{StartedAt: c.startedAt, Cell: cell, Target: cell, Since: stamp,
					Peers: []SteamRegionPeer{{testSteamHost, "80", newIP}}})
			}
			hint(33, at.Add(-time.Minute))
			scope := c.probeScopeLocked()
			if mode == "during-dns" {
				hint(170, at)
			}
			var calls atomic.Int32
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "during-prefix" {
					if r.Header.Get("Range") != "bytes=0-4095" {
						t.Error("speed request after stale prefix")
					}
					calls.Add(1)
					hint(170, at)
					w.Header().Set("Content-Range", "bytes 0-4095/1048576")
					w.Header().Set("Content-Length", "4096")
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(bytes.Repeat([]byte{'x'}, 4096))
					return
				}
				if r.Host != testSteamHost || r.Header.Get("Range") != "bytes=0-262143" {
					t.Error("unexpected target or range")
				}
				if calls.Add(1) == 1 {
					switch mode {
					case "switch", "batch", "mismatch":
						hint(170, at)
					case "return":
						hint(170, at)
						hint(33, at)
					case "same":
						hint(33, at)
					}
				}
				if mode == "same" {
					// Ensure a non-zero response time on Windows.
					time.Sleep(22 * time.Millisecond)
				}
				w.Header().Set("Content-Range", "bytes 0-262143/1048576")
				w.Header().Set("Content-Length", "262144")
				w.WriteHeader(http.StatusPartialContent)
				b := byte('x')
				if mode == "mismatch" {
					b = 'y'
				}
				_, _ = w.Write(bytes.Repeat([]byte{b}, steamSpeedProbeSize))
			}))
			defer origin.Close()
			s.dialTCP = func(ctx context.Context, _ *net.Dialer, target string) (net.Conn, error) {
				if target != oldIP+":80" && target != "5.6.7.99:80" {
					t.Error("unexpected destination")
				}
				return (&net.Dialer{}).DialContext(ctx, "tcp", origin.Listener.Addr().String())
			}
			candidates := []cdnCandidate{{oldIP, time.Now().Add(time.Minute)}}
			if mode == "batch" {
				// Use a third target outside both regional hints so that the
				// initial ranking has two equally eligible candidates.
				seedCDN(c, "a", "80", "5.6.7.99")
				candidates = append(candidates, cdnCandidate{"5.6.7.99", time.Now().Add(time.Minute)})
			}
			if mode == "during-prefix" || mode == "during-dns" {
				s.validateObservedSteam(t.Context(), scope, s.config.Adapters[0], testSteamHost, "1.2.3.4", testSteamChunk, bytes.Repeat([]byte{'x'}, 4096), 1<<20, candidates)
				if c.speedBudgetAttempts != 0 || calls.Load() > 1 || (calls.Load() == 0) != (mode == "during-dns") {
					t.Fatal("continued a stale batch", calls.Load(), c.speedBudgetAttempts)
				}
				return
			}
			s.measureSteamCandidates(t.Context(), scope, s.config.Adapters[0], testSteamHost, testSteamChunk, []byte("xxxx"), 1<<20, candidates)
			key := cdnKey{"a", testSteamHost, "80", oldIP}
			chosen, gen := c.useTrial("a", testSteamHost, "80", "1.2.3.4")
			if chosen != "" {
				c.releaseTrial(cdnKey{"a", testSteamHost, "80", chosen}, gen)
			}
			c.mu.Lock()
			defer c.mu.Unlock()
			e := c.entries[key]
			if calls.Load() != 1 || c.speedBudgetBytes != steamSpeedProbeSize+1 || e.Samples != 0 || e.Preferred || e.probeAttemptAt.IsZero() {
				t.Fatal("incorrect accounting or premature promotion")
			}
			if (mode == "mismatch") == e.Validated {
				t.Fatal("incorrect validation")
			}
			if mode == "same" {
				if chosen != oldIP || e.ProbeBPS <= 0 {
					t.Fatal("lost same-cell speed signal")
				}
			} else if chosen != newIP || e.ProbeBPS > 0 || !e.ProbedAt.IsZero() {
				t.Fatal("old sample affected new source list")
			}
		})
	}
}
