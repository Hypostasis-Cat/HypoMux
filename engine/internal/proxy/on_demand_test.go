package proxy

import (
	"sync"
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
				for part := range 2 {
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
						if delta > 0 {
							active[i].recordDownload((delta + uint64(part)) / 2)
						}
					}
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

func TestOnDemandRequiresInterleavedProgress(t *testing.T) {
	for _, tc := range []string{"serial", "serial-open", "overlap", "parallel-open", "cross-sample", "tiny-interleave", "background"} {
		t.Run(tc, func(t *testing.T) {
			p, pool, now := adaptiveFixture()
			p.demandRates = map[string]float64{"fast": 200 * 125000}
			start := func() *performanceLease {
				_, l := p.acquire(pool[:1], false, pool[0])
				l.attach()
				t.Cleanup(l.finish)
				return l
			}
			var a, b *performanceLease
			busy := tc == "overlap" || tc == "parallel-open" || tc == "cross-sample"
			for tick := 1; tick <= 4; tick++ {
				if a == nil {
					a = start()
				}
				if b == nil && tc != "serial" {
					b = start()
				}
				switch tc {
				case "serial", "serial-open":
					a.recordDownload(5 << 20)
					a.recordDownload(5 << 20)
					*now = now.Add(400 * time.Millisecond)
					if tc == "serial" {
						a.finish()
						a = nil
						b = start()
					}
					b.recordDownload(5 << 20)
					b.recordDownload(5 << 20)
					*now = now.Add(600 * time.Millisecond)
					if tc == "serial" {
						b.finish()
						b = nil
					}
				case "tiny-interleave":
					// Swapping two tiny packets at a chunk boundary is
					// insufficient evidence for spending a second link.
					a.recordDownload(10 << 20)
					b.recordDownload(1024)
					a.recordDownload(1024)
					b.recordDownload(10 << 20)
					*now = now.Add(time.Second)
				default:
					if tc == "background" {
						start().recordDownload(20 << 20)
					}
					size := uint64(5 << 20)
					if tc == "background" {
						size = 128 << 10
					}
					for range 2 {
						a.recordDownload(size)
						b.recordDownload(size)
					}
					*now = now.Add(time.Second)
					if tc == "overlap" || tc == "cross-sample" {
						a.finish()
						a = nil
						if tc == "overlap" {
							b.finish()
							b = nil
						}
					}
				}
				p.sample()
				if got := p.busy(pool[0]); got != (busy && tick >= 2) {
					t.Fatalf("tick %d eligible=%v", tick, got)
				}
			}
		})
	}
}

func TestDemandSampleAndCloseConcurrentWithDelivery(t *testing.T) {
	p, pool, now := adaptiveFixture()
	p.demandRates = map[string]float64{}
	var wg sync.WaitGroup
	for range 8 {
		_, l := p.acquire(pool[:1], false, pool[0])
		l.attach()
		wg.Go(func() {
			for range 1024 {
				l.recordDownload(32 << 10)
			}
			l.finish()
		})
	}
	for range 20 {
		// finish reads the test clock under this same lock.
		p.mu.Lock()
		*now = now.Add(time.Second)
		p.mu.Unlock()
		p.sample()
	}
	wg.Wait()
	link := p.link(pool[0])
	if link.bytes.Load() != 256<<20 || link.downloading != 0 || link.pending != 0 || len(link.leases) != 0 {
		t.Fatal("incorrect delivery accounting")
	}
}

func TestTCPActivityAndStandby(t *testing.T) {
	_, pool, now := adaptiveFixture()
	pool = append(pool, Adapter{Name: "spare", SourceIP: "127.0.0.3", Weight: 1})
	srv, err := New(Config{Strategy: StrategyElastic, Adapters: pool, Local: LocalPolicy{Links: map[string]LinkRule{
		"fast": {Role: "always", ReferenceMbps: 200}, "slow": {Role: "busy", Daily: 1}, "spare": {Role: "backup"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	s, p := srv.scheduler, srv.performance
	p.now = func() time.Time { return *now }
	dial := func() *performanceLease {
		_, l, ok := s.acquireTCP(nil, "")
		if !ok {
			t.Fatal("no route")
		}
		t.Cleanup(l.finish)
		return l
	}
	a, b, pending := dial(), dial(), dial()
	a.attach()
	b.attach()
	for tick := 1; tick <= 2; tick++ {
		for range 2 {
			a.recordDownload(5 << 20)
			b.recordDownload(5 << 20)
		}
		*now = now.Add(time.Second)
		p.sample()
		links := s.performanceSnapshot().Links
		main := links[0]
		if main.Activity.Pending != 1 || main.Activity.Downloading != 2 || main.ActiveDownloads != 3 || links[2].Activity.Standby != "backup" {
			t.Fatalf("counts=%+v, backup=%+v", main.Activity, links[2].Activity)
		}
		if tick == 1 && (links[1].Activity.Standby != "busy" || links[1].AllocationShare != 0 || main.AllocationShare != 0) {
			t.Fatal("standby had a target")
		}
		if tick == 2 && (links[1].Activity.Standby != "" || links[1].AllocationShare != .5) {
			t.Fatal("missing on-demand admission")
		}
	}
	pending.finish()
	a.finish()
	srv.registry.adapters["slow"].bytesDown.Store(1 << 20)
	links := s.performanceSnapshot().Links
	if links[0].Activity.Pending != 0 || links[0].Activity.Downloading != 1 || links[1].Activity.Standby != "quota" {
		t.Fatal("stale count or missing quota")
	}
	s.MarkFailure("fast")
	links = s.performanceSnapshot().Links
	if links[0].Activity.Standby != "unavailable" || links[2].Activity.Standby != "" {
		t.Fatal("backup did not take over")
	}
}

func TestOnDemandRecentCapacityAndHysteresis(t *testing.T) {
	var d downloadDemand
	now := time.Now()
	tick := func(rate uint64, blocked bool) bool {
		now = now.Add(time.Second)
		d.observe(now, time.Second, demandWindow{flows: 2, bytes: rate, largest: rate / 2, total: rate}, blocked, 0)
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
