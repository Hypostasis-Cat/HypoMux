package proxy

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

const repeatedEndpoint = "192.0.2.7:443"

func TestTargetTimeoutFailover(t *testing.T) {
	for _, role := range []string{"always", "backup", "busy"} {
		t.Run(role, func(t *testing.T) {
			srv := literalServer(t, role)
			s := srv.scheduler
			now := time.Now()
			s.health.now = func() time.Time { return now }
			var mainCalls, peerCalls int
			restored := false
			srv.dialTCP = func(ctx context.Context, d *net.Dialer, addr string) (net.Conn, error) {
				if d.LocalAddr.(*net.TCPAddr).IP.String() == "127.0.0.1" {
					mainCalls++
					if addr == repeatedEndpoint && !restored {
						return nil, os.ErrDeadlineExceeded
					}
				} else {
					peerCalls++
				}
				x, y := net.Pipe()
				y.Close()
				return x, nil
			}
			connect := func(target string) string {
				t.Helper()
				c, a, err := srv.dialUpstream(t.Context(), target, s, true, false)
				if err != nil {
					t.Fatal(err)
				}
				c.Close()
				return a.Name
			}
			for range 12 {
				if connect(repeatedEndpoint) != "slow" {
					t.Fatal("failed path selected")
				}
			}
			if mainCalls != 2 || peerCalls != 12 {
				t.Fatalf("attempts %d/%d", mainCalls, peerCalls)
			}
			if s.health.adapters["fast"].consecutiveFailures != 0 {
				t.Fatal("one target cooled the link")
			}
			if role != "always" {
				if connect("192.0.2.7:80") != "fast" || connect("192.0.2.8:443") != "fast" {
					t.Fatal("target leaked")
				}
			}
			now = now.Add(targetRetryDelay - time.Millisecond)
			if connect(repeatedEndpoint) != "slow" {
				t.Fatal("early expiry")
			}
			restored = true
			now = now.Add(time.Millisecond)
			before := mainCalls
			for range 2 {
				connect(repeatedEndpoint)
			}
			if mainCalls == before || s.targets.active.Load() {
				t.Fatal("hits postponed recovery")
			}
		})
	}
}

func TestTargetTimeoutEligibility(t *testing.T) {
	for _, tc := range []string{"once", "expired", "success", "cancelled", "quota", "cooldown", "family", "rebound", "explicit", "all-fail", "different-port", "different-ip", "other-traffic", "stale", "confirmed"} {
		t.Run(tc, func(t *testing.T) {
			srv := literalServer(t, "backup")
			s := srv.scheduler
			a, b := s.adapters[0], s.adapters[1]
			now := time.Now()
			s.health.now = func() time.Time { return now }
			report := func() { s.targetResult(repeatedEndpoint, b, a, now) }
			report()
			if tc == "expired" {
				now = now.Add(targetEvidenceWindow)
			}
			if tc != "once" {
				if tc == "other-traffic" {
					started := now
					now = now.Add(time.Millisecond)
					s.MarkSuccess(a.Name)
					s.targetResult("192.0.2.7:80", a, Adapter{}, started)
					s.targetResult(repeatedEndpoint, b, a, started)
				} else {
					report()
				}
			}
			dst := repeatedEndpoint
			switch tc {
			case "success", "stale":
				started := now
				now = now.Add(time.Millisecond)
				s.MarkSuccess(a.Name)
				s.targetResult(dst, a, Adapter{}, started)
				if tc == "stale" {
					for range 3 {
						s.targetResult(dst, b, a, started)
					}
				}
			case "all-fail":
				s.targetResult(dst, Adapter{}, Adapter{}, now)
			case "quota":
				s.links["slow"].rule.Daily = 1
				srv.registry.adapters["slow"].bytesDown.Store(1 << 20)
			case "cooldown":
				s.MarkFailure("slow")
			case "family":
				s.health.recordFamily(b, "tcp4", false)
			case "rebound":
				original := s.snapshot()
				next := s.snapshot()
				next.Adapters[1].SourceIP = "127.0.0.4"
				old := now
				now = now.Add(time.Second)
				s.update(next)
				s.update(original)
				for range 2 {
					s.targetResult(dst, b, a, old)
				}
			case "explicit":
				s.explicit = true
			case "different-port":
				dst = "192.0.2.7:444"
			case "different-ip":
				dst = "192.0.2.8:443"
			case "cancelled":
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				_, _, ok := s.dialSelection(ctx, nil, "", "192.0.2.7", dst, bindingKey{})
				if ok {
					t.Fatal("cancelled dial")
				}
				return
			}
			_, ok := s.targetPeer(dst)
			if ok != (tc == "confirmed" || tc == "other-traffic") {
				t.Fatalf("preferred=%t", ok)
			}
		})
	}
}

func TestTargetTimeoutBoundAndExpiry(t *testing.T) {
	s := literalServer(t, "always").scheduler
	now := time.Now()
	s.health.now = func() time.Time { return now }
	a, b := s.adapters[0], s.adapters[1]
	for i := 1; i <= maxTargetTimeouts+50; i++ {
		dst := fmt.Sprintf("[2001:db8::1]:%d", i)
		s.targetResult(dst, b, a, now)
		now = now.Add(time.Millisecond)
	}
	if n := len(s.targets.entries); n != maxTargetTimeouts || s.targets.expiry.Len() != n {
		t.Fatal(n)
	}
	if _, ok := s.targets.entries[literalEndpoint("[2001:db8::1]:1")]; ok {
		t.Fatal("oldest retained")
	}
	now = now.Add(targetEvidenceWindow)
	s.expireTargets()
	if s.targets.active.Load() || s.targets.expiry.Len() != 0 || len(s.targets.entries) != 0 {
		t.Fatal("expired entries retained")
	}
}

func TestTargetTimeoutConcurrentAdmission(t *testing.T) {
	s := literalServer(t, "backup").scheduler
	a, b := s.adapters[0], s.adapters[1]
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			for j := range 40 {
				if (i+j)%5 == 0 {
					s.targetResult(repeatedEndpoint, a, Adapter{}, time.Now())
				} else {
					s.targetResult(repeatedEndpoint, b, a, time.Now())
				}
				_, l, ok := s.dialSelection(t.Context(), nil, "", "192.0.2.7", repeatedEndpoint, bindingKey{})
				if !ok {
					t.Error("no available route")
				}
				l.finish()
				s.expireTargets()
			}
		})
	}
	wg.Wait()
}
