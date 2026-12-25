package proxy

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestHandshakeDelayAfterIndependentWins(t *testing.T) {
	s := literalServer(t, "always").scheduler
	a, b := s.adapters[0], s.adapters[1]
	now := time.Now()
	s.health.now = func() time.Time { return now }
	check := func(want time.Duration) {
		t.Helper()
		if got := s.handshakes.delay(repeatedEndpoint, a, b, now); got != want {
			t.Fatalf("delay = %v, want %v", got, want)
		}
		if len(s.targets.entries) != 0 || s.health.adapters[a.Name].timeoutFailures != 0 {
			t.Error("cancelled dial trained timeout or health")
		}
	}
	win := func(ms int) {
		start := now
		now = now.Add(time.Second)
		s.recordPeerWin(repeatedEndpoint, a, b, start, time.Duration(ms)*time.Millisecond)
	}
	old := now
	win(90)
	check(time.Second)
	s.recordPeerWin(repeatedEndpoint, a, b, old, 10*time.Millisecond)
	check(time.Second)
	win(30)
	check(270 * time.Millisecond)
	win(12)
	check(125 * time.Millisecond)
	win(420)
	check(time.Second)
	win(130)
	check(time.Second)
	win(70)
	check(390 * time.Millisecond)
	for _, target := range []string{"192.0.2.7:80", "192.0.2.70:443", "example.com:443"} {
		if s.handshakes.delay(target, a, b, now) != time.Second {
			t.Error("timing transferred to", target)
		}
	}
	if s.handshakes.delay(repeatedEndpoint, b, a, now) != time.Second {
		t.Error("affected reverse order")
	}
	// Ordinary success on the peer must not erase the hint.
	s.targetResult(repeatedEndpoint, b, Adapter{}, now)
	check(390 * time.Millisecond)
	now = now.Add(time.Millisecond)
	s.targetResult(repeatedEndpoint, a, Adapter{}, now)
	check(time.Second)
	s.recordPeerWin(repeatedEndpoint, a, b, old, 15*time.Millisecond)
	win(15)
	check(time.Second)
	win(15)
	check(125 * time.Millisecond)
	s.targetResult(repeatedEndpoint, Adapter{}, Adapter{}, now)
	check(time.Second)
}

func TestHandshakeHistoryBoundExpiryAndRebind(t *testing.T) {
	s := literalServer(t, "always").scheduler
	a, b := s.adapters[0], s.adapters[1]
	now := time.Now()
	s.health.now = func() time.Time { return now }
	old := now
	for i := range maxHandshakeTargets + 10 {
		for range 2 {
			s.recordPeerWin(fmt.Sprintf("[2001:db8::1]:%d", i+1), a, b, now, 40*time.Millisecond)
		}
	}
	if len(s.handshakes.entries) != maxHandshakeTargets {
		t.Fatal("unbounded handshake history")
	}
	now = now.Add(targetEvidenceWindow - time.Second)
	s.recordPeerWin("[2001:db8::1]:1", a, b, now, 30*time.Millisecond)
	now = now.Add(time.Second)
	s.expireTargets()
	if s.handshakes.active.Load() || len(s.handshakes.entries) != 0 {
		t.Fatal("wins renewed the lifetime")
	}
	next := s.snapshot()
	next.Adapters[1].SourceIP = "127.0.0.4"
	s.recordPeerWin(repeatedEndpoint, a, b, now, time.Millisecond)
	s.update(next)
	s.recordPeerWin(repeatedEndpoint, a, b, old, time.Millisecond)
	s.recordPeerWin(repeatedEndpoint, a, b, now, time.Millisecond)
	if s.handshakes.active.Load() {
		t.Fatal("late timing survived rebind")
	}
}

func TestDelayedWinnerChangesOnlyTheWait(t *testing.T) {
	srv := literalServer(t, "always")
	s, target := srv.scheduler, repeatedEndpoint
	a, b := s.adapters[0], s.adapters[1]
	recovering := false
	srv.dialTCP = func(ctx context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		if d.LocalAddr.(*net.TCPAddr).IP.String() == a.SourceIP && !recovering {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		x, y := net.Pipe()
		y.Close()
		return x, nil
	}
	for i := range 5 {
		recovering = i == 4
		conn, chosen, err := srv.dialUpstream(t.Context(), target, s, true, false)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		if (chosen.Name == a.Name) != recovering {
			t.Fatal("unexpected winner", chosen.Name)
		}
		got := s.handshakes.delay(target, a, b, s.health.now())
		if (got < time.Second) != (i == 2 || i == 3) {
			t.Fatalf("request %d delay %v, history %+v", i+1, got, s.handshakes.entries[literalEndpoint(target)])
		}
		if s.targets.active.Load() || s.health.adapters[a.Name].timeoutFailures != 0 {
			t.Fatal("cancellation counted as timeout")
		}
	}
}
