package dns

import (
	"context"
	"errors"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestDNSDefaultsStayBehindAdapterWhenCustomListIsEmpty(t *testing.T) {
	cfg := DefaultConfig()
	cfg.CustomFirst = true
	binding := loopbackBinding
	binding.DNSServers = []string{"192.0.2.53"}
	want := []string{"192.0.2.53", "223.5.5.5", "119.29.29.29"}
	if got := LegacyServers(cfg, binding); !slices.Equal(got, want) {
		t.Fatalf("built-ins took priority over adapter servers: %v", got)
	}
}

func TestDNSManualPriorityAndFallbacks(t *testing.T) {
	binding := loopbackBinding
	binding.DNSServers = []string{"192.0.2.3", "192.0.2.2"}
	for _, first := range []bool{false, true} {
		cfg, err := NormalizeConfig(Config{Policy: PolicyOff, CustomFirst: first, LegacyServers: []string{"192.0.2.1", "192.0.2.2", "192.0.2.1"}})
		if err != nil {
			t.Fatal(err)
		}
		r, err := New(t.Context(), cfg, func(ctx context.Context, network, address string, b Binding) (net.Conn, error) {
			return answeringConnection(t, "192.0.2.44", 60, 0, network), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"192.0.2.3", "192.0.2.2", "192.0.2.1", "223.5.5.5", "119.29.29.29"}
		if first {
			want[0], want[2] = want[2], want[0]
		}
		if got := LegacyServers(r.config, binding); !slices.Equal(got, want) {
			t.Fatalf("first=%t: %v", first, got)
		}
		answer, err := r.Resolve(t.Context(), Query{Domain: "priority.example", Binding: binding})
		if err != nil || answer.Server != want[0]+":53" {
			t.Fatal(first, answer, err)
		}
		status := r.Status()
		if (first && status.PreferredLegacyCount != 2) || (!first && status.PreferredLegacyCount != 0) {
			t.Fatal(status)
		}
	}
}

func TestSequentialEncryptedDNS(t *testing.T) {
	for _, kind := range []string{"doh", "dot"} {
		t.Run(kind, func(t *testing.T) {
			var r *Resolver
			if kind == "doh" {
				f := newDoHFixture(t, false, func(w http.ResponseWriter, req *http.Request) { serveDoHAnswer(t, w, req) })
				r = f.resolver
				r.config.Policy = PolicyCustom
				r.config.DoHServers = []string{"https://192.0.2.1", "https://example.com/dns-query", "https://192.0.2.99"}
				endpoint := ConfigEndpoints(r.config)[1]
				endpoint.IP = f.endpoint.IP
				f.trust(t, loopbackBinding, endpoint)
			} else {
				f := newDoTFixture(t, false, nil)
				f.trust(t, loopbackBinding, f.endpoint)
				r = f.resolver
				r.config.DoTServers = []string{"tls://192.0.2.1", "tls://example.com:8853", "tls://192.0.2.99"}
			}
			r.config.Sequential = true
			r.config.QueryTimeout = 1500 * time.Millisecond
			old := r.dial
			start := time.Now()
			var firstStarted, unexpected atomic.Bool
			r.dial = func(ctx context.Context, network, addr string, b Binding) (net.Conn, error) {
				host, _, _ := net.SplitHostPort(addr)
				switch host {
				case "192.0.2.1":
					firstStarted.Store(true)
					<-ctx.Done()
					return nil, ctx.Err()
				case "192.0.2.99":
					unexpected.Store(true)
					return nil, errors.New("queried lower-priority server after success")
				}
				// The HTTP transport can finish canceling the failed dial
				// asynchronously. Measure the request budget, not goroutine exit.
				if !firstStarted.Load() || time.Since(start) < 400*time.Millisecond {
					unexpected.Store(true)
				}
				if network == "udp4" {
					return answeringConnection(t, "192.0.2.53", 60, 0, network), nil
				}
				return old(ctx, network, addr, b)
			}
			answer, err := r.Resolve(t.Context(), Query{Domain: "ordered.example", Binding: loopbackBinding})
			if err != nil || answer.Transport != kind || unexpected.Load() || !firstStarted.Load() || !r.Status().Sequential {
				t.Fatalf("incorrect sequential lookup: %+v, %v, firstStarted=%t unexpected=%t", answer, err, firstStarted.Load(), unexpected.Load())
			}
			if status := r.Status(); status.DoHSuccesses+status.DoTSuccesses != 1 {
				t.Fatalf("expected one encrypted lookup, got DoH=%d DoT=%d", status.DoHSuccesses, status.DoTSuccesses)
			}
		})
	}
}
