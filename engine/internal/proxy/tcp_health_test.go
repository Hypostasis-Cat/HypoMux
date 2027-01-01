package proxy

import (
	"context"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

func testTCPPath(h *healthTable, a Adapter) *familyHealth {
	return h.families[familyHealthKey{performanceKey(a), "ipv4"}]
}

func compareTestTimeout(h *healthTable, a Adapter, target string, started time.Time, activity tcpActivity) {
	k := familyHealthKey{performanceKey(a), "ipv4"}
	p := h.families[k]
	h.compareTCP(k, tcpObservation{path: p, start: started, reason: "connect_timeout", trial: p.level > 0}, target, activity)
}

func healthTestPipe() net.Conn {
	c, p := net.Pipe()
	p.Close()
	return c
}

func TestIPv6TimeoutDoesNotExcludeWorkingIPv4(t *testing.T) {
	a := Adapter{Name: "a", SourceIP: "127.0.0.1", SourceIPv6: "2001:db8::1"}
	b := Adapter{Name: "b", SourceIP: "127.0.0.2", SourceIPv6: "2001:db8::2"}
	s, err := New(Config{Adapters: []Adapter{a, b}})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	s.health.now = func() time.Time { return now }
	s.health.recordFamily(a, "tcp4", true)
	count := 0
	s.dialTCP = func(_ context.Context, d *net.Dialer, target string) (net.Conn, error) {
		if d.LocalAddr.(*net.TCPAddr).IP.String() == a.SourceIPv6 {
			count++
			return nil, os.ErrDeadlineExceeded
		}
		return healthTestPipe(), nil
	}
	targets := []string{"[2001:db8:1::1]:443", "[2001:db8:2::1]:443", "[2001:db8:3::1]:443"}
	for i := 0; i < 15 && count < 3; i++ {
		now = now.Add(time.Second)
		c, _, err := s.dialUpstream(t.Context(), targets[i%3], s.scheduler, true, false)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	h, _ := s.health.snapshot()
	if v := s.health.familySnapshot(a, "tcp6").TCP; v == nil || v.Phase != "paused" {
		t.Errorf("IPv6 TCP not paused: %+v", v)
	}
	if count != 3 || h["a"].State != "healthy" {
		t.Errorf("IPv6 timeouts=%d whole NIC=%s", count, h["a"].State)
	}
	used := 0
	for range 4 {
		c, via, err := s.dialUpstream(t.Context(), "192.0.2.5:443", s.scheduler, true, false)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		if via.Name == a.Name {
			used++
		}
	}
	if used != 2 {
		t.Fatalf("IPv4 via a=%d/4, want half", used)
	}
}

func TestConcurrentUnreachableDoesNotExcludeOtherTargets(t *testing.T) {
	for _, n := range []int{1, 4, 32} {
		s, err := New(Config{Adapters: []Adapter{{Name: "a", SourceIP: "127.0.0.1"}, {Name: "b", SourceIP: "127.0.0.2"}}})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		s.health.now = func() time.Time { return now }
		entered := make(chan struct{}, 2*n)
		release := make(chan struct{})
		s.dialTCP = func(ctx context.Context, d *net.Dialer, target string) (net.Conn, error) {
			if d.LocalAddr.(*net.TCPAddr).IP.String() == "127.0.0.1" && target == "192.0.2.1:443" {
				entered <- struct{}{}
				select {
				case <-release:
					return nil, &os.SyscallError{Syscall: "connect", Err: unreachableHost}
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return healthTestPipe(), nil
		}
		var wg sync.WaitGroup
		for range 2 * n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c, via, err := s.dialUpstream(t.Context(), "192.0.2.1:443", s.scheduler, true, false)
				if err != nil {
					t.Error(err)
					return
				}
				c.Close()
				if via.Name != "b" {
					t.Errorf("via=%s", via.Name)
				}
			}()
		}
		deadline := time.After(3 * time.Second)
		for range n {
			select {
			case <-entered:
			case <-deadline:
				close(release)
				wg.Wait()
				t.Fatal("missing concurrent dial")
			}
		}
		close(release)
		wg.Wait()
		h, _ := s.health.snapshot()
		if v := s.health.familySnapshot(s.scheduler.adapters[0], "tcp4").TCP; v == nil || v.Rounds != 1 || v.Failures != n || v.Phase != "observing" {
			t.Errorf("burst of %d attempts: %+v", n, v)
		}
		if h["a"].State != "healthy" || !s.health.familyAvailable(s.scheduler.adapters[0], "tcp4") {
			t.Errorf("%d concurrent failures: state=%s, delay=%s", n, h["a"].State, h["a"].CooldownUntil.Sub(now))
		}
	}
}
