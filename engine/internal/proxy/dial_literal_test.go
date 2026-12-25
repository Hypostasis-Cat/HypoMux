package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func literalServer(t *testing.T, role string) *Server {
	t.Helper()
	_, pool, _ := adaptiveFixture()
	s, err := New(Config{ConnectTimeout: 300 * time.Millisecond, Strategy: StrategyElastic, Adapters: pool,
		Local: LocalPolicy{Links: map[string]LinkRule{"fast": {Role: "always"}, "slow": {Role: role}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.performance.mu.Lock()
		defer s.performance.mu.Unlock()
		for _, l := range s.performance.links {
			if l.load != 0 || len(l.leases) != 0 {
				t.Errorf("outstanding dial: %d/%d", l.load, len(l.leases))
			}
		}
	})
	return s
}

func TestLiteralStandbyBudget(t *testing.T) {
	for _, tc := range []string{"unresponsive", "slow-primary", "cancel", "exhausted", "cooling", "one-family", "busy"} {
		t.Run(tc, func(t *testing.T) {
			role := "backup"
			if tc == "busy" {
				role = "busy"
			}
			s := literalServer(t, role)
			switch tc {
			case "exhausted":
				s.scheduler.links["slow"].rule.Daily = 1
				s.registry.adapters["slow"].bytesDown.Store(1 << 20)
			case "cooling":
				s.scheduler.MarkFailure("slow")
			case "one-family":
				s.scheduler.adapters[1].SourceIP = ""
				s.scheduler.adapters[1].SourceIPv6 = "::1"
			}
			var firstDone, second atomic.Bool
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			start := time.Now()
			s.dialTCP = func(c context.Context, d *net.Dialer, _ string) (net.Conn, error) {
				if d.LocalAddr.(*net.TCPAddr).IP.String() == "127.0.0.1" {
					defer firstDone.Store(true)
					switch tc {
					case "cancel":
						cancel()
						return nil, c.Err()
					case "slow-primary":
						select {
						case <-c.Done():
							return nil, c.Err()
						case <-time.After(220 * time.Millisecond):
						}
					case "cooling", "exhausted", "one-family":
						deadline, _ := c.Deadline()
						if deadline.Sub(start) < 295*time.Millisecond {
							t.Error("shortened a single eligible path")
						}
					default:
						<-c.Done()
						return nil, c.Err()
					}
				} else {
					if !firstDone.Load() {
						t.Error("standby dial overlapped the primary")
					}
					second.Store(true)
					select {
					case <-c.Done():
						return nil, c.Err()
					case <-time.After(15 * time.Millisecond):
					}
				}
				x, y := net.Pipe()
				y.Close()
				return x, nil
			}
			conn, adapter, err := s.dialUpstream(ctx, "192.0.2.7:443", s.scheduler, true, false)
			if conn != nil {
				defer conn.Close()
			}
			if tc == "cancel" {
				if conn != nil || !errors.Is(err, context.Canceled) || second.Load() {
					t.Fatal("retried cancellation", err)
				}
				return
			}
			wantBackup := tc == "unresponsive" || tc == "busy"
			if err != nil || conn == nil || second.Load() != wantBackup || (adapter.Name == "slow") != wantBackup {
				t.Fatalf("adapter=%s backup=%t err=%v", adapter.Name, second.Load(), err)
			}
		})
	}
}

func TestLiteralDelayedHandshake(t *testing.T) {
	for _, tc := range []string{"peer-wins", "primary-wins", "both-fail", "cancel", "peer-retired", "fast-path"} {
		t.Run(tc, func(t *testing.T) {
			s := literalServer(t, "always")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls atomic.Int32
			otherStarted := make(chan struct{})
			var loser net.Conn
			s.dialTCP = func(c context.Context, d *net.Dialer, _ string) (net.Conn, error) {
				calls.Add(1)
				first := d.LocalAddr.(*net.TCPAddr).IP.String() == "127.0.0.1"
				if !first {
					close(otherStarted)
				}
				switch tc {
				case "fast-path":
				case "peer-retired":
					if first {
						s.scheduler.update(SchedulingConfig{Strategy: StrategyElastic, Adapters: s.scheduler.adapterPool()[:1]})
						time.Sleep(200 * time.Millisecond)
					}
				case "cancel":
					if !first {
						cancel()
					}
					<-c.Done()
					return nil, c.Err()
				case "both-fail":
					select {
					case <-otherStarted:
					case <-c.Done():
					}
					return nil, os.ErrDeadlineExceeded
				default:
					if first == (tc == "primary-wins") {
						select {
						case <-otherStarted:
						case <-c.Done():
							return nil, c.Err()
						}
					} else {
						<-c.Done()
						// Deliberately return a late socket, after the winner.
						x, y := net.Pipe()
						loser = y
						return x, nil
					}
				}
				x, y := net.Pipe()
				y.Close()
				return x, nil
			}
			conn, a, err := s.dialUpstream(ctx, "192.0.2.8:443", s.scheduler, true, false)
			if conn != nil {
				defer conn.Close()
			}
			want := int32(2)
			if tc == "fast-path" || tc == "peer-retired" {
				want = 1
			}
			if calls.Load() != want {
				t.Fatalf("dials=%d want=%d", calls.Load(), want)
			}
			if tc == "both-fail" || tc == "cancel" {
				if err == nil || conn != nil {
					t.Fatal("missing failure")
				}
				if tc == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				return
			}
			if err != nil || conn == nil || (a.Name == "slow") != (tc == "peer-wins") {
				t.Fatal(a.Name, err)
			}
			if want == 2 {
				if loser == nil {
					t.Fatal("second socket never completed")
				}
				defer loser.Close()
				_ = loser.SetReadDeadline(time.Now().Add(time.Second))
				if _, err := loser.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
					t.Fatal("loser socket leaked", err)
				}
			}
			if s.health.adapters["fast"].timeoutFailures != 0 || s.health.adapters["slow"].timeoutFailures != 0 {
				t.Fatal("cancelled race counted as outage")
			}
		})
	}
}

func TestLiteralOverlappingTimeoutEvidence(t *testing.T) {
	for _, tc := range []string{"primary-timeout", "peer-timeout", "cancelled-timeout"} {
		t.Run(tc, func(t *testing.T) {
			s := literalServer(t, "always")
			peerStarted := make(chan struct{})
			s.dialTCP = func(ctx context.Context, d *net.Dialer, _ string) (net.Conn, error) {
				first := d.LocalAddr.(*net.TCPAddr).IP.String() == "127.0.0.1"
				if !first {
					close(peerStarted)
				}
				select {
				case <-peerStarted:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				if first != (tc == "peer-timeout") {
					if tc == "cancelled-timeout" {
						// Simulate a dialer reporting a timeout after cancellation.
						<-ctx.Done()
					}
					return nil, os.ErrDeadlineExceeded
				}
				time.Sleep(20 * time.Millisecond)
				x, y := net.Pipe()
				y.Close()
				return x, nil
			}
			conn, _, err := s.dialUpstream(t.Context(), "192.0.2.9:443", s.scheduler, true, false)
			if err != nil {
				t.Fatal(err)
			}
			conn.Close()
			for name, state := range s.health.adapters {
				want := tc == "primary-timeout" && name == "fast" || tc == "peer-timeout" && name == "slow"
				if (state.timeoutFailures == 1) != want || state.timeoutFailures > 1 {
					t.Fatalf("%s: got %d timeouts, want evidence=%t", name, state.timeoutFailures, want)
				}
			}
		})
	}
}

func TestLiteralFailedReserveRestoresPrimaryDeadline(t *testing.T) {
	s := literalServer(t, "backup")
	target := "192.0.2.50:443"
	var primary, backup int
	s.dialTCP = func(c context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		if d.LocalAddr.(*net.TCPAddr).IP.String() == "127.0.0.1" {
			primary++
			if primary == 1 {
				<-c.Done()
				return nil, c.Err()
			}
			deadline, _ := c.Deadline()
			if time.Until(deadline) < 275*time.Millisecond {
				t.Error("cut primary a second time")
			}
			x, y := net.Pipe()
			y.Close()
			return x, nil
		}
		backup++
		return nil, os.ErrDeadlineExceeded
	}
	if c, _, err := s.dialUpstream(t.Context(), target, s.scheduler, true, false); err == nil || c != nil {
		t.Fatal("unexpected success")
	}
	if s.scheduler.retryMiss == nil {
		t.Fatal("missing failed reserve")
	}
	c, a, err := s.dialUpstream(t.Context(), target, s.scheduler, true, false)
	if err != nil || a.Name != "fast" || backup != 1 {
		t.Fatalf("retry on %s, backup calls %d, %v", a.Name, backup, err)
	}
	c.Close()
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	plan := func(dst string) literalRetry {
		return s.scheduler.literalPlan(ctx, s.scheduler.adapters[0], map[string]struct{}{"fast": {}}, "tcp4", dst)
	}
	if plan("192.0.2.51:443").at.IsZero() {
		t.Fatal("unrelated destination affected")
	}
	s.scheduler.retryMiss.until = time.Now().Add(-time.Second)
	if plan(target).at.IsZero() {
		t.Fatal("miss did not expire")
	}
}

func TestLiteralOverlapRequiresOrdinaryPaths(t *testing.T) {
	for _, name := range []string{"backup", "busy", "metered", "nonelastic", "explicit", "cancel-soon", "rebind", "normal"} {
		t.Run(name, func(t *testing.T) {
			s := literalServer(t, "always").scheduler
			a := s.adapters[0]
			timeout := time.Second
			switch name {
			case "backup", "busy":
				s.links["slow"].rule.Role = name
			case "metered":
				s.links["slow"].rule.Monthly = 10
			case "nonelastic":
				s.setStrategy(StrategyAdaptive)
			case "explicit":
				s.explicit = true
			case "cancel-soon":
				timeout = 75 * time.Millisecond
			case "rebind":
				a.SourceIP = "127.0.0.4"
			}
			ctx, stop := context.WithTimeout(t.Context(), timeout)
			defer stop()
			p := s.literalPlan(ctx, a, map[string]struct{}{"fast": {}}, "tcp4", "192.0.2.8:80")
			if p.overlap != (name == "normal") {
				t.Fatal("unexpected overlap", p)
			}
			if (name == "explicit" || name == "cancel-soon" || name == "rebind") != p.at.IsZero() {
				t.Fatal("unexpected reserve", p)
			}
		})
	}
}
