package proxy

import (
	"context"
	"fmt"
	"net"
	"testing"
)

func BenchmarkSchedulerAcquire(b *testing.B) {
	for _, tc := range []struct {
		name, strategy string
		size           int
		udp, retry     bool
	}{
		{"TCP/RoundRobin", StrategyRoundRobin, 2, false, false},
		{"TCP/Weighted", StrategyWeighted, 2, false, false},
		{"TCP/Adaptive", StrategyAdaptive, 2, false, false},
		{"TCP/AdaptiveRetry", StrategyAdaptive, 8, false, true},
		{"TCP/Latency", StrategyLatency, 2, false, false},
		{"UDP/Adaptive", StrategyAdaptive, 2, true, false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			pool := make([]Adapter, tc.size)
			for i := range pool {
				pool[i] = Adapter{Name: fmt.Sprint("adapter", i), SourceIP: fmt.Sprint("192.0.2.", i+1), Weight: i + 1}
			}
			s := newScheduler(pool, tc.strategy == StrategyWeighted)
			s.setStrategy(tc.strategy)
			s.setLatency(newLatencyTable())
			s.performance, s.udpPerformance = newPerformanceTable(), newUDPPerformanceTable()
			for _, p := range []*performanceTable{s.performance, s.udpPerformance} {
				p.allocation.reset(pool, p.now())
				p.allocation.state = "adapting"
			}
			excluded := map[string]struct{}{}
			if tc.retry {
				excluded[pool[0].Name] = struct{}{}
			}
			b.ReportAllocs()
			for b.Loop() {
				var lease *performanceLease
				if tc.udp {
					_, lease, _ = s.acquireUDP(excluded, "203.0.113.1:443")
				} else {
					_, lease, _ = s.acquireTCP(excluded, "cdn.example", "cdn.example")
				}
				if lease == nil {
					b.Fatal("missing reservation")
				}
				lease.finish()
			}
		})
	}
}

// Exercise the TUN IP path including family selection, binding, bookkeeping
// and release. Only the OS socket dial is replaced, so no network is needed.
func BenchmarkLiteralTCPDial(b *testing.B) {
	_, adapters, _ := adaptiveFixture()
	s, err := New(Config{Adapters: adapters, Strategy: StrategyAdaptive})
	if err != nil {
		b.Fatal(err)
	}
	stub := &halfCloseConn{}
	s.dialTCP = func(context.Context, *net.Dialer, string) (net.Conn, error) {
		return stub, nil
	}
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		conn, _, err := s.dialUpstream(ctx, "203.0.113.1:443", s.scheduler, true, s.shouldTuneTCP(""))
		if err != nil {
			b.Fatal(err)
		}
		_ = conn.Close()
	}
}
