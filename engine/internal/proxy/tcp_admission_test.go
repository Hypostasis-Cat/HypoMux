package proxy

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testAdmissionServer(t *testing.T) (*Server, Adapter, *time.Time) {
	t.Helper()
	a := Adapter{Name: "a", SourceIP: "127.0.0.1", SourceIPv6: "2001:db8::1"}
	s, err := New(Config{Adapters: []Adapter{a, {Name: "b", SourceIP: "127.0.0.2", SourceIPv6: "2001:db8::2"}}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.health.now = func() time.Time { return now }
	return s, a, &now
}

func TestAdmissionTrialIsSharedAndCancelledTrialReleases(t *testing.T) {
	srv, a, now := testAdmissionServer(t)
	s, h := srv.scheduler, srv.health
	fail := func(target string) { *now = now.Add(time.Second); compareTestTimeout(h, a, target, *now, tcpIdle) }
	fail("x")
	fail("y")
	var first, other tcpDialEvidence
	if !first.begin(s, a, "tcp4") || other.begin(s, a, "tcp4") {
		t.Fatal("limited admission not exclusive")
	}
	first.release(h)
	fail("z")
	if h.familyAvailable(a, "tcp4") || !h.familyAvailable(a, "udp4") || !h.familyAvailable(a, "tcp6") {
		t.Fatal("transport or family leaked")
	}
	h.recordFamily(a, "udp4", true)
	s.MarkSuccess(a.Name)
	if h.familyAvailable(a, "tcp4") {
		t.Fatal("UDP write cleared TCP protection")
	}
	*now = now.Add(2 * time.Second)
	var started sync.WaitGroup
	var trials atomic.Int32
	start := make(chan struct{})
	done := make(chan struct{})
	var finished sync.WaitGroup
	for i := range 32 {
		started.Add(1)
		finished.Add(1)
		channel := s
		if i%2 == 1 {
			channel = newScheduler(s.adapters, false, h)
		}
		go func() {
			defer finished.Done()
			<-start
			var probe tcpDialEvidence
			if probe.begin(channel, a, "tcp4") {
				trials.Add(1)
			}
			started.Done()
			<-done
			probe.release(h)
		}()
	}
	close(start)
	started.Wait()
	close(done)
	finished.Wait()
	if trials.Load() != 1 {
		t.Fatalf("admitted trials %d", trials.Load())
	}
	// Cancellation cannot hold the next trial or bump a backoff.
	var cancelled tcpDialEvidence
	if !cancelled.begin(s, a, "tcp4") {
		t.Fatal("trial leaked")
	}
	cancelled.release(h)
	var retry tcpDialEvidence
	if !retry.begin(s, a, "tcp4") {
		t.Fatal("cancelled trial leaked")
	}
	retry.failure(s, a, "tcp4", os.ErrDeadlineExceeded)
	retry.compare(s, a, "tcp4", "other.example", nil)
	retry.release(h)
	v := h.familySnapshot(a, "tcp4").TCP
	if v == nil || v.Phase != "paused" || v.RetryAt.Sub(*now) != 5*time.Second {
		t.Fatalf("retry=%+v", v)
	}
	*now = now.Add(5 * time.Second)
	h.recordFamily(a, "tcp4", true)
	if h.familySnapshot(a, "tcp4").TCP != nil {
		t.Fatal("new handshake didn't restore admission")
	}
	changes := srv.Snapshot(false).HealthChanges
	raw, _ := json.Marshal(changes)
	if len(changes) < 4 || changes[len(changes)-1].Reason != "connected" || strings.Contains(string(raw), "other.example") {
		t.Fatalf("changes=%s", raw)
	}
}

func TestAdmissionIgnoresStaleEvidenceAndOldBinding(t *testing.T) {
	srv, a, now := testAdmissionServer(t)
	h := srv.health
	start := *now
	*now = now.Add(2 * time.Second)
	for _, ms := range []int{480, 20, 350, 0} {
		compareTestTimeout(h, a, "same", start.Add(time.Duration(ms)*time.Millisecond), tcpIdle)
	}
	if v := h.familySnapshot(a, "tcp4").TCP; v == nil || v.Rounds != 1 || v.Failures != 4 {
		t.Fatalf("out of order: %+v", v)
	}
	compareTestTimeout(h, a, "other", *now, tcpIdle)
	if v := h.familySnapshot(a, "tcp4").TCP; v == nil || v.Phase != "limited" {
		t.Fatalf("second round: %+v", v)
	}
	*now = now.Add(tcpEvidenceTTL)
	if v := h.familySnapshot(a, "tcp4").TCP; v != nil {
		t.Fatalf("stale: %+v", v)
	}
	for _, target := range []string{"x", "y", "z"} {
		*now = now.Add(time.Second)
		compareTestTimeout(h, a, target, *now, tcpIdle)
	}
	deadline := testTCPPath(h, a).until
	*now = now.Add(time.Second)
	compareTestTimeout(h, a, "old", now.Add(-2*time.Second), tcpIdle)
	if !testTCPPath(h, a).until.Equal(deadline) {
		t.Fatal("late failure extended deadline")
	}
	*now = deadline.Add(time.Millisecond)
	compareTestTimeout(h, a, "old", deadline.Add(-time.Second), tcpIdle)
	if h.familySnapshot(a, "tcp4").TCP.Phase != "probing" {
		t.Fatal("old failure promoted retry")
	}
	k := familyHealthKey{performanceKey(a), "ipv4"}
	old := tcpObservation{path: h.families[k], reason: "unreachable", start: *now, trial: true}
	h.retainPaths([]Adapter{srv.scheduler.adapters[1]})
	h.mu.Lock()
	h.addPathsLocked(a)
	h.mu.Unlock()
	h.compareTCP(k, old, "x", tcpIdle)
	if h.familySnapshot(a, "tcp4").TCP != nil {
		t.Fatal("retired binding contaminated new path")
	}
}

func TestAdmissionAllPausedPreferEarlierRetryButKeepFallback(t *testing.T) {
	srv, a, now := testAdmissionServer(t)
	b := srv.scheduler.adapters[1]
	for _, link := range []Adapter{b, a} {
		for _, target := range []string{"x", "y", "z"} {
			*now = now.Add(tcpRoundGap)
			compareTestTimeout(srv.health, link, target, *now, tcpIdle)
		}
	}
	var tried []string
	srv.dialTCP = func(_ context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		ip := d.LocalAddr.(*net.TCPAddr).IP.String()
		tried = append(tried, ip)
		if ip == b.SourceIP {
			return nil, os.ErrDeadlineExceeded
		}
		return healthTestPipe(), nil
	}
	c, _, err := srv.dialUpstream(t.Context(), "192.0.2.5:443", srv.scheduler, true, false)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if len(tried) != 2 || tried[0] != b.SourceIP || tried[1] != a.SourceIP {
		t.Fatalf("dials=%v", tried)
	}
	if p := testTCPPath(srv.health, b); p.level != 1 {
		t.Fatal("forced fallback escalated backoff")
	}
}

func TestAdmissionOfflinePeerCannotBlockLastTCPRoute(t *testing.T) {
	srv, a, now := testAdmissionServer(t)
	for _, target := range []string{"x", "y", "z"} {
		*now = now.Add(time.Second)
		compareTestTimeout(srv.health, a, target, *now, tcpIdle)
	}
	srv.scheduler.MarkFailure("b")
	srv.dialTCP = func(_ context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		if d.LocalAddr.(*net.TCPAddr).IP.String() != a.SourceIP {
			t.Fatal("a whole-interface failure displaced the only viable TCP route")
		}
		return healthTestPipe(), nil
	}
	c, _, err := srv.dialUpstream(t.Context(), "192.0.2.1:443", srv.scheduler, true, false)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestAdmissionLastLegalPathCanRecover(t *testing.T) {
	srv, a, now := testAdmissionServer(t)
	s, h := srv.scheduler, srv.health
	for _, target := range []string{"x", "y", "z"} {
		*now = now.Add(time.Second)
		compareTestTimeout(h, a, target, *now, tcpIdle)
	}
	s.links = map[string]*policyLink{"b": {rule: LinkRule{Role: "always", Daily: 1, DayBytes: 1 << 20}}}
	srv.dialTCP = func(_ context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		if d.LocalAddr.(*net.TCPAddr).IP.String() != a.SourceIP {
			t.Error("used exhausted adapter")
		}
		return healthTestPipe(), nil
	}
	c, via, err := srv.dialUpstream(t.Context(), "192.0.2.1:443", s, true, false)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if via.Name != a.Name || h.familySnapshot(a, "tcp4").TCP != nil {
		t.Fatal("last route failed to recover")
	}
}

func TestAdmissionDomainKeepsLastResolvingFamily(t *testing.T) {
	for _, dualAnswer := range []bool{false, true} {
		a := Adapter{Name: "dual", SourceIP: "127.0.0.1", SourceIPv6: "::1"}
		srv, err := New(Config{Adapters: []Adapter{a}})
		if err != nil {
			t.Fatal(err)
		}
		var v6 []string
		if dualAnswer {
			v6 = []string{"2001:db8::1"}
		}
		dualStackTestResolver(t, srv, []string{"192.0.2.1"}, v6, 0)
		now := time.Now()
		srv.health.now = func() time.Time { return now }
		for _, target := range []string{"x", "y", "z"} {
			now = now.Add(time.Second)
			compareTestTimeout(srv.health, a, target, now, tcpIdle)
		}
		srv.dialTCP = func(_ context.Context, d *net.Dialer, _ string) (net.Conn, error) {
			is6 := d.LocalAddr.(*net.TCPAddr).IP.To4() == nil
			if is6 != dualAnswer {
				t.Errorf("dialed v6=%t, dualAnswer=%t", is6, dualAnswer)
			}
			return healthTestPipe(), nil
		}
		c, _, err := srv.dialUpstream(t.Context(), "test.example:443", srv.scheduler, false, false)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		if srv.health.familyAvailable(a, "tcp4") == dualAnswer {
			t.Error("only actual IPv4 success should clear IPv4 protection")
		}
	}
}

func TestAdmissionMixedFamilySuccessDoesNotProveFailure(t *testing.T) {
	srv, a, now := testAdmissionServer(t)
	for i := range 4 {
		*now = now.Add(time.Second)
		var attempt tcpDialEvidence
		if !attempt.begin(srv.scheduler, a, "tcp6") {
			t.Fatal("IPv6 blocked")
		}
		attempt.failure(srv.scheduler, a, "tcp6", os.ErrDeadlineExceeded)
		attempt.compare(srv.scheduler, a, "tcp4", []string{"one", "two"}[i%2], nil)
		attempt.release(srv.health)
	}
	if srv.health.familySnapshot(a, "tcp6").TCP != nil {
		t.Fatal("IPv4 result trained IPv6")
	}
}

func TestAdmissionBackoffTailIsBounded(t *testing.T) {
	srv, a, now := testAdmissionServer(t)
	for range 32 {
		for _, target := range []string{"one", "two", "three"} {
			*now = now.Add(time.Second)
			compareTestTimeout(srv.health, a, target, *now, tcpIdle)
		}
		srv.health.recordFamily(a, "tcp4", true)
	}
	tail := srv.health.recentChanges()
	if len(tail) != healthHistorySize || tail[0].Sequence <= 1 {
		t.Fatal("unbounded or missing sequence")
	}
	for i := 1; i < len(tail); i++ {
		if tail[i].Sequence != tail[i-1].Sequence+1 {
			t.Fatal("unexpected gap")
		}
	}
}
