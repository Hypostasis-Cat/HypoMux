package proxy

import (
	"testing"
	"time"
)

func TestElasticSharedStartupWindow(t *testing.T) {
	const dest = "files.example:443"
	s, p, now := startupFixture()
	first := startPayload(t, s, &tcpArrival{endpoint: dest})
	second := startPayload(t, s, &tcpArrival{endpoint: dest})
	a, b := &tcpArrival{endpoint: dest}, &tcpArrival{endpoint: dest}
	wait := func(req *tcpArrival, want time.Duration) {
		t.Helper()
		if _, l, ok := s.tcpAttempt(req, nil, "files.example"); ok || l != nil || req.wait != want || p.decisions != 2 {
			t.Fatalf("wait %v, want %v, decisions %d", req.wait, want, p.decisions)
		}
	}
	wait(a, startupWindow)
	*now = now.Add(15 * time.Millisecond)
	wait(b, startupWindow-15*time.Millisecond)
	*now = now.Add(startupWindow - 15*time.Millisecond)
	first.bytes.Add(256 << 10)
	second.bytes.Add(32 << 10)
	wait(b, startupWindow)
	wait(a, startupWindow)
	*now = now.Add(startupWindow)
	first.bytes.Add(256 << 10)
	second.bytes.Add(32 << 10)
	if startPayload(t, s, a).link != first.link || startPayload(t, s, b).link != first.link || p.decisions != 4 {
		t.Fatal("lost a common measurement")
	}
}

func TestElasticStartupRemainingBudget(t *testing.T) {
	for _, tc := range []struct {
		name        string
		late        time.Duration
		firstUseful bool
	}{
		{"silent", time.Millisecond, false},
		{"exact-fit", 0, false},
		{"one-window-left", time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, now := startupFixture()
			const dest = "files.example:443"
			first := startPayload(t, s, &tcpArrival{endpoint: dest})
			second := startPayload(t, s, &tcpArrival{endpoint: dest})
			next := &tcpArrival{endpoint: dest}
			if _, _, ok := s.tcpAttempt(next, nil, "files.example"); ok {
				t.Fatal("missing observation")
			}
			add := func() {
				first.bytes.Add(64 << 10)
				second.bytes.Add(512 << 10)
			}
			*now = now.Add(startupBudget - 2*startupWindow + tc.late)
			if tc.firstUseful {
				add()
			}
			if tc.name == "silent" {
				startPayload(t, s, next)
				startPayload(t, s, &tcpArrival{endpoint: dest})
				if p.decisions != 4 || p.reasons["elastic-start"] != 0 || !p.allocation.burst.done {
					t.Fatal("unexpected selection after silence")
				}
				return
			}
			windows := 2
			if tc.firstUseful {
				windows = 1
			}
			for range windows {
				if _, _, ok := s.tcpAttempt(next, nil, "files.example"); ok || next.wait != startupWindow {
					t.Fatal("released a viable measurement", next.wait)
				}
				*now = now.Add(startupWindow)
				add()
			}
			if startPayload(t, s, next).link != second.link || p.reasons["elastic-start"] != 1 {
				t.Fatal("valid pair discarded")
			}
		})
	}
}
