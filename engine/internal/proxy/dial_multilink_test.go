package proxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"syscall"
	"testing"
	"time"
)

func threeLinkPool(t *testing.T, timeout time.Duration) *Server {
	t.Helper()
	s, err := New(Config{
		Adapters: []Adapter{
			{Name: "a", SourceIP: "127.0.0.1"},
			{Name: "b", SourceIP: "127.0.0.2"},
			{Name: "c", SourceIP: "127.0.0.3"},
		},
		Channels:          []Channel{{Name: ChannelAggregation, AdapterNames: []string{"a", "b", "c"}}},
		SparseNICChannels: true,
		ConnectTimeout:    timeout,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.performance.mu.Lock()
		defer s.performance.mu.Unlock()
		for _, l := range s.performance.links {
			if l.load != 0 || len(l.leases) != 0 {
				t.Errorf("leaked reservations: %d/%d", l.load, len(l.leases))
			}
		}
	})
	return s
}

func TestThreeLinkTCPTimeoutFallback(t *testing.T) {
	s := threeLinkPool(t, 600*time.Millisecond)
	var calls []string
	s.dialTCP = func(ctx context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		ip := d.LocalAddr.(*net.TCPAddr).IP.String()
		calls = append(calls, ip)
		if ip == "127.0.0.1" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		x, y := net.Pipe()
		y.Close()
		return x, nil
	}
	conn, via, err := s.dialUpstream(t.Context(), "192.0.2.4:443", s.schedulerForChannel(ChannelAggregation), true, false)
	if conn != nil {
		conn.Close()
	}

	if err != nil || conn == nil || len(calls) != 2 || calls[0] == calls[1] || via.Name == "a" {
		t.Fatalf("missing fallback: calls=%v via=%s err=%v", calls, via.Name, err)
	}
}

func TestThreeLinkTCPRetryRotation(t *testing.T) {
	s := threeLinkPool(t, time.Second)
	var calls []string
	s.dialTCP = func(ctx context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		ip := d.LocalAddr.(*net.TCPAddr).IP.String()
		calls = append(calls, ip)
		if ip != "127.0.0.2" {
			return nil, syscall.ECONNREFUSED
		}
		x, y := net.Pipe()
		y.Close()
		return x, nil
	}
	successes := 0
	for range 6 {
		before := len(calls)
		conn, via, err := s.dialUpstream(t.Context(), "192.0.2.4:443", s.schedulerForChannel(ChannelAggregation), true, false)
		if conn != nil {
			conn.Close()
		}
		if len(calls)-before > 2 {
			t.Fatal("exceeded attempt limit")
		}
		if err == nil && via.Name == "b" {
			successes++
		} else if !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatal(err)
		}
	}

	if successes != 6 {
		t.Fatalf("healthy middle adapter skipped: %v", calls)
	}
}

func TestThreeLinkFailedBackupDoesNotSuppressAnother(t *testing.T) {
	s := threeLinkPool(t, 420*time.Millisecond)
	s.scheduler.links = map[string]*policyLink{
		"b": {rule: LinkRule{Role: "backup"}},
		"c": {rule: LinkRule{Role: "backup"}},
	}
	var calls []string
	s.dialTCP = func(ctx context.Context, d *net.Dialer, _ string) (net.Conn, error) {
		ip := d.LocalAddr.(*net.TCPAddr).IP.String()
		calls = append(calls, ip)
		switch ip {
		case "127.0.0.1":
			<-ctx.Done()
			return nil, ctx.Err()
		case "127.0.0.2":
			return nil, syscall.ECONNREFUSED
		}
		x, y := net.Pipe()
		y.Close()
		return x, nil
	}
	for attempt := range 2 {
		conn, via, err := s.dialUpstream(t.Context(), "192.0.2.4:443", s.scheduler, true, false)
		if conn != nil {
			conn.Close()
		}
		if attempt == 0 && !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("missing first backup failure: %v, %v", calls, err)
		}
		if attempt == 1 && (err != nil || via.Name != "c") {
			t.Fatalf("second backup suppressed: %v, %v", calls, err)
		}
	}
	if !slices.Equal(calls, []string{"127.0.0.1", "127.0.0.2", "127.0.0.1", "127.0.0.3"}) {
		t.Fatalf("unexpected failover order: %v", calls)
	}
}

func TestThreeLinkUpdateClearsRotationAndRejectsLateMiss(t *testing.T) {
	s := threeLinkPool(t, time.Second).scheduler
	before := s.snapshot()
	started := time.Now()
	s.health.now = func() time.Time { return started.Add(time.Second) }
	for _, size := range []int{3, 2, 3, 2} {
		next := before
		next.Adapters = next.Adapters[:size]
		s.update(next)
		for _, want := range next.Adapters {
			got, ok := s.Select(nil)
			if !ok || got.Name != want.Name {
				t.Fatalf("size %d selected %s, want %s", size, got.Name, want.Name)
			}
		}
		s.Select(nil)
	}
	s.rememberMiss(&literalMiss{first: performanceKey(before.Adapters[0]), peer: performanceKey(before.Adapters[1]), target: "192.0.2.4:443"}, started)
	if s.retryMiss != nil {
		t.Fatal("stale failure reinstated after pool update")
	}
}

func TestThreeLinkIPv4SkipsUnusableNAT64(t *testing.T) {
	s, err := New(Config{Adapters: []Adapter{
		{Name: "no-dns", SourceIPv6: "2001:db8::1"},
		{Name: "wrong-family", SourceIPv6: "2001:db8::2", DNSServers: []string{"192.0.2.53"}},
		{Name: "native", SourceIP: "127.0.0.3"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	s.ctx = t.Context()
	s.dialTCP = func(_ context.Context, _ *net.Dialer, _ string) (net.Conn, error) {
		x, y := net.Pipe()
		y.Close()
		return x, nil
	}
	dst := netip.MustParseAddrPort("192.0.2.4:443")
	conn, via, err := s.dialUpstream(t.Context(), dst.String(), s.scheduler, true, false)
	if conn != nil {
		conn.Close()
	}
	if err != nil || via.Name != "native" {
		t.Fatalf("TCP selected %s: %v", via.Name, err)
	}
	s.dialUDP = func(_ context.Context, _ *net.Dialer, _ string) (net.Conn, error) {
		return udpSetupResult(1, nil), nil
	}
	a := udpAssociation{server: s, scheduler: s.scheduler, channel: ChannelAggregation}
	flow, err := a.createFlow(netip.MustParseAddrPort("127.0.0.1:4321"), dst, []byte{1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer flow.close()
	if flow.adapter.Name != "native" {
		t.Fatalf("UDP selected %s", flow.adapter.Name)
	}
}

func TestThreeLinkReserveEligibility(t *testing.T) {
	for _, tc := range []string{"healthy", "one-ready", "all-cooling", "explicit", "cancel-soon", "retired", "other-backup"} {
		t.Run(tc, func(t *testing.T) {
			s := threeLinkPool(t, time.Second).scheduler
			s.setStrategy(StrategyElastic)
			first := s.adapters[0]
			budget := time.Second
			switch tc {
			case "one-ready":
				s.MarkFailure("c")
			case "all-cooling":
				s.MarkFailure("b")
				s.MarkFailure("c")
			case "explicit":
				s.explicit = true
			case "cancel-soon":
				budget = 50 * time.Millisecond
			case "retired":
				first.SourceIP = "127.0.0.10"
			case "other-backup":
				s.rememberMiss(&literalMiss{first: performanceKey(first), peer: performanceKey(s.adapters[1]), target: "192.0.2.4:443"}, time.Now())
			}
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			defer cancel()
			p := s.literalPlan(ctx, first, map[string]struct{}{"a": {}}, "tcp4", "192.0.2.4:443")
			want := tc == "healthy" || tc == "one-ready" || tc == "other-backup"
			if p.overlap || (!p.at.IsZero()) != want {
				t.Fatalf("unexpected plan: %+v", p)
			}
		})
	}
}
