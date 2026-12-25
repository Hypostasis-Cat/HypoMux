package proxy

import (
	"testing"
	"time"
)

func TestOnDemandThresholds(t *testing.T) {
	const mib = 1 << 20
	for _, tc := range []struct {
		name         string
		ref, streams int
		bytes        uint64
		join         int
	}{
		{"idle", 200, 2, 0, 0},
		{"light", 200, 2, 512 << 10, 0},
		{"high", 200, 2, 20 * mib, 2},
		{"slow-wan", 5, 2, 512 << 10, 2},
		{"auto-light", 0, 2, 512 << 10, 0},
		{"auto-steady", 0, 2, 20 * mib, 3},
		{"growing", 0, 4, 2 * mib, 7},
		{"more-without-gain", 100, 4, 5 * mib, 3},
		{"single", 200, 1, 20 * mib, 0},
		{"pending", 200, 2, 20 * mib, 0},
		{"trickle", 200, 2, 20 * mib, 0},
		{"blocked", 200, 2, 20 * mib, 0},
		{"burst", 200, 2, 20 * mib, 0},
		{"completed", 200, 2, 20 * mib, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, pool, now := adaptiveFixture()
			srv, err := New(Config{Adapters: pool, Local: LocalPolicy{DisableStartup: true, Links: map[string]LinkRule{
				"fast": {Role: "always", ReferenceMbps: tc.ref}, "slow": {Role: "busy"},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			p, s := srv.performance, srv.scheduler
			p.now = func() time.Time { return *now }
			active := make([]*performanceLease, tc.streams)
			for tick := 1; tick <= 8; tick++ {
				n, rate := tc.streams, tc.bytes
				switch tc.name {
				case "growing":
					rate <<= min(4, tick-1)
				case "more-without-gain":
					if tick <= 2 {
						n = 2
					}
				case "burst":
					if tick > 1 {
						rate = 0
					}
				}
				for i := range n {
					if active[i] == nil {
						_, l := p.acquire(pool[:1], false, pool[0])
						if tc.name != "pending" {
							l.attach()
						}
						active[i] = l
					}
					delta := rate / uint64(n)
					if tc.name == "trickle" {
						delta = 128 << 10
						if i == 0 {
							delta = rate - (128 << 10)
						}
					}
					active[i].bytes.Add(delta)
					active[i].link.bytes.Add(delta)
				}
				if tc.name == "blocked" {
					active[0].link.blocked.Add(int64(600 * time.Millisecond))
				}
				*now = now.Add(time.Second)
				if tc.name == "completed" {
					for i, l := range active {
						l.finish()
						active[i] = nil
					}
				}
				p.sample()
				got := len(s.candidatesLocked(nil, "")) == 2
				if got != (tc.join > 0 && tick >= tc.join) {
					t.Fatalf("second %d eligible=%t expected join=%d", tick, got, tc.join)
				}
			}
			for _, l := range active {
				l.finish()
			}
			*now = now.Add(time.Second)
			p.sample()
			if len(s.candidatesLocked(nil, "")) != 1 {
				t.Fatal("idle retained the helper")
			}
			if x, ok := s.Select(map[string]struct{}{"fast": {}}); !ok || x.Name != "slow" {
				t.Fatal("idle helper unavailable on failure")
			}
		})
	}
}

func TestOnDemandRecentCapacityAndHysteresis(t *testing.T) {
	var d downloadDemand
	now := time.Now()
	tick := func(rate uint64, blocked bool) bool {
		now = now.Add(time.Second)
		d.observe(now, time.Second, demandWindow{2, rate, rate / 2}, blocked, 0)
		return now.Before(d.busyUntil)
	}
	for range 3 {
		tick(20<<20, false)
	}
	if !tick(2<<20, false) || tick(2<<20, false) {
		t.Fatal("one low window should be tolerated")
	}
	for range 5 {
		if tick(2<<20, false) {
			t.Fatal("lost recent capacity")
		}
	}
	now = now.Add(time.Minute)
	for range 3 {
		tick(2<<20, false)
	}
	if !now.Before(d.busyUntil) {
		t.Fatal("old capacity prevented recovery")
	}
	if tick(2<<20, true) {
		t.Fatal("blocked receiver kept helper")
	}
}

func TestOnDemandWaitsForEligiblePrimaries(t *testing.T) {
	_, pool, _ := adaptiveFixture()
	pool = append(pool, Adapter{Name: "metered", SourceIP: "127.0.0.3", Weight: 1})
	srv, err := New(Config{Adapters: pool, Local: LocalPolicy{Links: map[string]LinkRule{"metered": {Role: "busy", Daily: 1}}}})
	if err != nil {
		t.Fatal(err)
	}
	s, p := srv.scheduler, srv.performance
	p.link(pool[0]).busyUntil = p.now().Add(time.Minute)
	if len(s.candidatesLocked(nil, "")) != 2 {
		t.Fatal("idle primary bypassed")
	}
	if len(s.candidatesLocked(map[string]struct{}{"slow": {}}, "")) != 2 {
		t.Fatal("unavailable primary blocked helper")
	}
	p.link(pool[1]).busyUntil = p.now().Add(time.Minute)
	if len(s.candidatesLocked(nil, "")) != 3 {
		t.Fatal("missing helper")
	}
	srv.registry.adapters["metered"].bytesDown.Store(1 << 20)
	if len(s.candidatesLocked(nil, "")) != 2 {
		t.Fatal("spent quota bypassed")
	}
}
