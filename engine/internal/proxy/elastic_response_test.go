package proxy

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

func TestElasticResponseEvidence(t *testing.T) {
	for _, tc := range []string{"silent", "reverse", "no-startup", "jitter", "unrelated", "idle", "one-request", "pending",
		"upload", "slow-first-byte", "both", "blocked", "peer-blocked", "trickle", "recover", "sleep", "metered", "rebind"} {
		t.Run(tc, func(t *testing.T) {
			_, pool, clock := adaptiveFixture()
			local := LocalPolicy{DisableStartup: tc == "no-startup"}
			if tc == "metered" {
				local.Links = map[string]LinkRule{"slow": {Role: "always", Daily: 100}}
			}
			srv, err := New(Config{Strategy: StrategyElastic, Adapters: pool, Local: local})
			if err != nil {
				t.Fatal(err)
			}
			s, p := srv.scheduler, srv.performance
			p.now = func() time.Time { return *clock }
			s.health.now = p.now
			silent := 0
			if tc == "reverse" {
				silent = 1
			}
			const target = "files.example:443"
			reserve := func(dst string) (int, *performanceLease) {
				t.Helper()
				a, l, ok := s.tcpAttempt(&tcpArrival{target: dst}, nil, "files.example")
				if !ok {
					t.Fatal("no eligible link")
				}
				t.Cleanup(l.finish)
				if a.Name == pool[0].Name {
					return 0, l
				}
				return 1, l
			}
			var base [2][]*performanceLease
			for range 8 {
				i, l := reserve(target)
				l.attach()
				base[i] = append(base[i], l)
			}
			step := time.Second
			sample := func(deliver bool) {
				for i, group := range base {
					for _, l := range group {
						if i == silent {
							if deliver {
								l.recordDownload(384 << 10)
							}
						} else if deliver || tc != "both" {
							l.recordDownload(256 << 10)
						}
					}
				}
				*clock = clock.Add(step)
				p.sample()
			}
			for range 6 {
				sample(true)
			}
			sample(false)
			if tc == "jitter" {
				*clock = clock.Add(80 * time.Millisecond)
				step = 920 * time.Millisecond
			}
			dst := target
			if tc == "unrelated" {
				dst = "files.example:80"
			}
			for n := range 4 {
				_, l := reserve(dst)
				if tc == "pending" {
					continue
				}
				l.attach()
				var up atomic.Uint64
				l.trackUpload(&up)
				switch {
				case tc == "upload":
					up.Add(128 << 10)
				case tc == "idle", tc == "one-request" && n > 0:
				default:
					up.Add(100)
				}
				if tc == "slow-first-byte" {
					// Even one response byte before the next sample rules
					// out a completely silent path.
					l.recordDownload(1)
				}
			}
			switch tc {
			case "blocked":
				base[silent][0].link.blocked.Add(int64(700 * time.Millisecond))
			case "peer-blocked":
				base[1-silent][0].link.blocked.Add(int64(700 * time.Millisecond))
			case "trickle":
				base[silent][0].recordDownload(4096)
			case "sleep":
				*clock = clock.Add(5 * time.Second)
			case "rebind":
				config := s.snapshot()
				config.Adapters[silent].SourceIP = "127.0.0.4"
				s.update(config)
			}
			sample(false)
			if tc == "jitter" {
				if s.performanceSnapshot().Links[silent].Activity.NoReply {
					t.Fatal("counted a request younger than one second")
				}
				step = time.Second + 100*time.Microsecond
				sample(false)
				step = time.Second
			}
			guard := tc == "silent" || tc == "reverse" || tc == "no-startup" || tc == "recover" || tc == "jitter"
			snap := s.performanceSnapshot()
			if snap.Links[silent].Activity.NoReply != guard || snap.Links[1-silent].Activity.NoReply {
				t.Fatalf("wrong response guard: %+v", snap.Links[silent].Activity)
			}
			if !guard {
				return
			}
			if i, _ := reserve("other.example:443"); i != silent {
				t.Error("another target was restricted")
			}
			for range 6 {
				if i, _ := reserve(target); i == silent {
					t.Error("still routed to silent link")
				}
			}
			if p.reasons["elastic-no-reply"] == 0 || s.health.adapters[pool[silent].Name].timeoutFailures != 0 {
				t.Error("missing redirect or incorrect timeout")
			}
			if tc == "recover" {
				sample(true)
				if s.performanceSnapshot().Links[silent].Activity.NoReply {
					t.Fatal("recovered link still restricted")
				}
				return
			}
			sample(false)
			trials := 0
			for range 8 {
				if i, _ := reserve(target); i == silent {
					trials++
				}
			}
			if trials != 1 {
				t.Fatalf("expected a single recovery opportunity, got %d", trials)
			}
			for range 3 {
				sample(false)
			}
			if s.performanceSnapshot().Links[silent].Activity.NoReply {
				t.Fatal("idle reservations renewed the guard")
			}
		})
	}
}

func TestResponseHistoryBoundAndGeneration(t *testing.T) {
	_, pool, clock := adaptiveFixture()
	var a adaptiveAllocation
	a.reset(pool, *clock)
	old := &performanceLease{slot: &a.slots[0]}
	for n := range maxResponseTargets + 20 {
		old.destination = responseKey(fmt.Sprintf("files.example:%d", n+1))
		a.countResponse(old, true)
	}
	if len(a.responses) != maxResponseTargets {
		t.Fatal("response history not bounded", len(a.responses))
	}
	a.reset(pool, *clock)
	a.countResponse(old, true)
	if len(a.responses) != 0 {
		t.Fatal("stale binding trained a new allocation")
	}
}
