package proxy

import (
	"context"
	"io"
	"testing"
	"time"
)

func startupFixture() (*scheduler, *performanceTable, *time.Time) {
	p, links, now := adaptiveFixture()
	s := newScheduler(links, false)
	s.setStrategy(StrategyElastic)
	s.performance = p
	return s, p, now
}

func startPayload(t *testing.T, s *scheduler, req *tcpArrival) *performanceLease {
	t.Helper()
	_, lease, ok := s.tcpAttempt(req, nil, "files.example", "files.example")
	if !ok || req.wait != 0 {
		t.Fatal("unexpected startup delay", req.wait)
	}
	lease.attach()
	t.Cleanup(lease.finish)
	return lease
}

func TestElasticFirstBurstUsesOnlySameDestinationPayload(t *testing.T) {
	const target = "files.example:443"
	s, p, now := startupFixture()
	first := startPayload(t, s, &tcpArrival{endpoint: target})
	second := startPayload(t, s, &tcpArrival{endpoint: target})
	if first.link == second.link {
		t.Fatal("blindly preferred a link")
	}
	next := &tcpArrival{endpoint: target}
	fourth := &tcpArrival{endpoint: target}
	for tick := range 2 {
		for _, request := range []*tcpArrival{next, fourth} {
			if _, l, ok := s.tcpAttempt(request, nil, "files.example"); ok || l != nil || request.wait <= 0 {
				t.Fatal("reserved before observing both paths", tick)
			}
		}
		if p.decisions != 2 {
			t.Fatal("polling consumed a slot")
		}
		for _, w := range []struct {
			l *performanceLease
			n int
		}{{first, 32 << 10}, {second, 512 << 10}} {
			if _, err := (performanceWriter{writer: io.Discard, lease: w.l}).Write(make([]byte, w.n)); err != nil {
				t.Fatal(err)
			}
		}
		*now = now.Add(startupWindow)
	}
	if startPayload(t, s, next).link != second.link || startPayload(t, s, fourth).link != second.link || p.reasons["elastic-start"] != 2 {
		t.Fatal("did not reuse the faster stream")
	}
	if p.allocation.elastic.samples[1].windows != 0 {
		t.Fatal("prefix counted as a full sample")
	}
}

func TestElasticStartupBoundaries(t *testing.T) {
	for _, scenario := range []string{"endpoint", "blocked", "filtered", "closed", "deadline", "rebind", "cooldown", "suspend", "sticky", "strategy", "explicit"} {
		t.Run(scenario, func(t *testing.T) {
			s, p, now := startupFixture()
			const dest = "files.example:443"
			first := startPayload(t, s, &tcpArrival{endpoint: dest})
			startPayload(t, s, &tcpArrival{endpoint: dest})
			req := &tcpArrival{endpoint: dest}
			if _, _, ok := s.tcpAttempt(req, nil, "files.example"); ok {
				t.Fatal("no sampling interval")
			}
			var excluded map[string]struct{}
			switch scenario {
			case "endpoint":
				req = &tcpArrival{endpoint: "other.example:443"}
			case "blocked":
				first.link.blocked.Add(int64(startupWindow))
			case "filtered":
				excluded = map[string]struct{}{"fast": {}}
			case "closed":
				first.finish()
			case "deadline":
				*now = now.Add(startupBudget)
			case "rebind":
				s.adapters[0].SourceIP = "127.0.0.3"
			case "cooldown":
				p.allocation.cooldownUntil = now.Add(time.Second)
			case "suspend":
				*now = now.Add(10 * time.Second)
			case "sticky":
				s.sticky = map[string]stickyEntry{"files.example": {key: performanceKey(s.adapters[1]), until: time.Now().Add(time.Minute)}}
			case "strategy":
				s.setStrategy(StrategyAdaptive)
			case "explicit":
				s.explicit = true
			}
			a, l, ok := s.tcpAttempt(req, excluded, "files.example")
			if !ok || l == nil || req.wait > 0 || p.reasons["elastic-start"] != 0 {
				t.Fatal("did not fall back safely", a, req.wait)
			}
			if (scenario == "filtered" || scenario == "sticky") && a.Name != "slow" {
				t.Fatal("overrode constrained route", a)
			}
			l.finish()
		})
	}
}

func TestElasticStartupCancelDoesNotReserve(t *testing.T) {
	s, p, _ := startupFixture()
	const dest = "files.example:443"
	startPayload(t, s, &tcpArrival{endpoint: dest})
	startPayload(t, s, &tcpArrival{endpoint: dest})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan bool, 1)
	go func() {
		_, l, ok := s.dialSelection(ctx, nil, "files.example", "files.example", dest, bindingKey{})
		done <- ok || l != nil
	}()
	deadline := time.Now().Add(time.Second)
	for {
		p.mu.Lock()
		waiting := p.allocation.burst.arrivals > 0
		p.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("poll did not start")
		}
		time.Sleep(time.Millisecond)
	}
	// Another destination can reserve immediately while the first waits.
	startPayload(t, s, &tcpArrival{endpoint: "cdn.example:443"})
	cancel()
	select {
	case got := <-done:
		if got || p.decisions != 3 {
			t.Fatal("cancelled request spent a reservation")
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation blocked")
	}
}

func TestElasticStartupOptOut(t *testing.T) {
	s, p, _ := startupFixture()
	s.links = map[string]*policyLink{"fast": {rule: LinkRule{Role: "always", ReferenceMbps: 4}}, "slow": {rule: LinkRule{Role: "always", ReferenceMbps: 500}}}
	p.disableStartup = true
	for i := range 4 {
		next := startPayload(t, s, &tcpArrival{endpoint: "files.example:443"})
		if next.link != p.link(s.adapters[i%2]) {
			t.Fatal("opt-out changed rotation")
		}
	}
	if p.allocation.burst != nil {
		t.Fatal("opt-out captured a burst")
	}
}

func TestElasticStartupReferenceRequiresBothLinksAndConfirmation(t *testing.T) {
	for _, tc := range []struct {
		fast, slow int
		confirm    bool
		wantHint   bool
	}{
		{0, 100, false, false}, {100, 0, false, false}, {150, 50, false, false},
		{100, 4, true, true}, {100, 4, false, true},
	} {
		s, p, now := startupFixture()
		s.links = map[string]*policyLink{"fast": {rule: LinkRule{Role: "always", ReferenceMbps: tc.slow}}, "slow": {rule: LinkRule{Role: "always", ReferenceMbps: tc.fast}}}
		const dest = "files.example:443"
		first := startPayload(t, s, &tcpArrival{endpoint: dest})
		if (first.link == p.link(s.adapters[1])) != tc.wantHint {
			t.Fatal("unjustified first choice", tc)
		}
		req := &tcpArrival{endpoint: dest}
		if tc.wantHint {
			for range 2 {
				if _, _, ok := s.tcpAttempt(req, nil, "files.example"); ok {
					t.Fatal("assumed nominal goodput", tc)
				}
				if tc.confirm {
					first.bytes.Add(800000)
				} else {
					first.bytes.Add(40000)
				}
				*now = now.Add(100 * time.Millisecond)
			}
		}
		second := startPayload(t, s, req)
		if (first.link == second.link) != tc.confirm {
			t.Fatal("did not verify declared speed", tc)
		}
	}
}
