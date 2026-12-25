package services

import (
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func rangeBalanceFixture(now time.Time, fast int) *rangePlan {
	p := newRangePlan(&localTransfers{}, []*http.Client{{}, {}}, 128*downloadBlock, &atomic.Int64{})
	for i := range 2 {
		p.balance.record(i*2+fast, fast, now.Add(-100*time.Millisecond), now)
		p.balance.record(i*2+1-fast, 1-fast, now.Add(-500*time.Millisecond), now)
	}
	return p
}

func TestLocalRangeBalance(t *testing.T) {
	for fast := range 2 {
		slow := 1 - fast
		now := time.Now()
		p := rangeBalanceFixture(now, fast)
		b := &p.balance
		if p.chooseWorkerLink(slow, 60, now) != fast || p.chooseWorkerLink(slow+2, 59, now) != slow {
			t.Fatal("expected a single trial")
		}
		for range 6 {
			b.record(fast, fast, now, now.Add(100*time.Millisecond))
		}
		b.record(slow, fast, now.Add(-time.Millisecond), now.Add(100*time.Millisecond))
		if b.trial.samples != 1 || p.chooseWorkerLink(slow+2, 50, now.Add(110*time.Millisecond)) != slow {
			t.Fatal("accepted repeated or pre-trial measurements")
		}
		for _, id := range []int{fast + 2, fast + 4, fast + 6, slow} {
			b.record(id, fast, now, now.Add(120*time.Millisecond))
		}
		// Four out of five transfers dropped to 5/6 of their earlier speed.
		// Aggregate gain cannot pay for the other interface's lost stream.
		now = now.Add(150 * time.Millisecond)
		if b.count != 0 || p.chooseWorkerLink(slow, 40, now) != slow || !b.retryAt[fast].After(now) {
			t.Fatal("failed to revert a saturated receiver")
		}

		p = rangeBalanceFixture(now, fast)
		for round := range 2 {
			id := slow + round*2
			if p.chooseWorkerLink(id, 60, now) != fast {
				t.Fatal("missed a useful shift", round)
			}
			for _, worker := range []int{fast, fast + 2, fast + 4, fast + 6, slow, slow + 2}[:5+round] {
				p.balance.record(worker, fast, now, now.Add(100*time.Millisecond))
			}
			now = now.Add(110 * time.Millisecond)
		}
		for id := range rangeWorkers {
			want := fast
			if id == slow+4 || id == slow+6 {
				want = slow
			}
			if got := p.chooseWorkerLink(id, 30, now); got != want {
				t.Fatalf("fast=%d worker=%d got=%d want=%d", fast, id, got, want)
			}
		}
		for range 2 {
			p.balance.record(slow+4, slow, now, now.Add(15*time.Millisecond))
		}
		if p.chooseWorkerLink(slow, 25, now.Add(20*time.Millisecond)) != slow || p.balance.count != 0 {
			t.Fatal("kept old allocation after reversal")
		}
	}
}

func TestLocalRangePlacementGuards(t *testing.T) {
	now := time.Now()
	p := rangeBalanceFixture(now, 0)
	p.balance.recent[1][1] = blockSample{}
	if p.chooseWorkerLink(1, 60, now) != 1 || p.chooseWorkerLink(1, 4, now) != 0 || p.balance.count != 0 {
		t.Fatal("a single slow sample must only affect the short tail")
	}
	p.balance.recent[1][0].rate *= 1.5
	if p.chooseWorkerLink(1, 4, now) != 1 {
		t.Fatal("insufficient evidence for the tail")
	}
	for _, tc := range []string{"stale", "failed", "quota", "equal", "one-fast"} {
		t.Run(tc, func(t *testing.T) {
			p := rangeBalanceFixture(now, 0)
			at := now
			switch tc {
			case "stale":
				at = now.Add(6 * time.Second)
			case "failed":
				p.links[0].avoidUntil = now.Add(time.Second)
			case "quota":
				p.clients[0].Transport = &meteredTransport{book: &usageBook{data: map[string]LinkUsage{"a": {Day: time.Now().Format("2006-01-02"), DayBytes: 1 << 20}}}, link: config.LocalLink{ID: "a", Daily: 1}}
			case "equal":
				p.balance.recent[1] = p.balance.recent[0]
			case "one-fast":
				p.balance.recent[0][1] = blockSample{}
			}
			for _, n := range []int64{30, 2} {
				if p.chooseWorkerLink(1, n, at) != 1 || p.balance.count != 0 {
					t.Fatal("moved a worker", n)
				}
			}
		})
	}
}

func TestLocalSeventhWorkerNeedsHeadroom(t *testing.T) {
	for _, tc := range []string{"maintained", "saturated", "stale-slow", "narrow", "reversed"} {
		t.Run(tc, func(t *testing.T) {
			now := time.Now()
			p := rangeBalanceFixture(now, 0)
			for _, id := range []int{1, 3} {
				if p.chooseWorkerLink(id, 100, now) != 0 {
					t.Fatal("missing prior trial")
				}
				for _, w := range []int{0, 2, 4, 6, 1, 3}[:rangeWorkers/2+p.balance.count] {
					p.balance.record(w, 0, now, now.Add(100*time.Millisecond))
				}
				now = now.Add(101 * time.Millisecond)
			}
			if p.balance.count != 2 || !p.balance.trial.started.IsZero() {
				t.Fatal("unconfirmed 6+2")
			}
			if tc != "stale-slow" {
				elapsed := 500 * time.Millisecond
				if tc == "narrow" {
					elapsed = 370 * time.Millisecond
				}
				p.balance.record(5, 1, now.Add(-elapsed), now)
			}
			chosen := p.chooseWorkerLink(5, 80, now)
			if tc == "stale-slow" || tc == "narrow" {
				if chosen != 1 || p.balance.count != 2 {
					t.Fatal("borrowed without recent evidence")
				}
				return
			}
			if chosen != 0 || p.chooseWorkerLink(7, 79, now) != 1 {
				t.Fatal("expected exactly one remaining slow worker")
			}
			dt := 100 * time.Millisecond
			if tc == "saturated" {
				dt = 117 * time.Millisecond
			}
			for _, w := range []int{0, 1, 2, 3, 4, 5, 6} {
				p.balance.record(w, 0, now, now.Add(dt))
			}
			now = now.Add(dt)
			if tc == "saturated" {
				if p.balance.count != 2 || p.chooseWorkerLink(5, 60, now) != 1 || !p.balance.retryAt[0].After(now) {
					t.Fatal("kept a non-paying trial")
				}
				return
			}
			if p.balance.count != 3 || p.chooseWorkerLink(7, 60, now) != 1 {
				t.Fatal("missing 7+1 split")
			}
			if tc == "reversed" {
				p.balance.record(7, 1, now, now.Add(20*time.Millisecond))
				if p.chooseWorkerLink(5, 60, now.Add(20*time.Millisecond)) != 1 || p.balance.count != 0 {
					t.Fatal("old allocation survived a reversal")
				}
			}
		})
	}
}

func TestLocalComparisonRecommendation(t *testing.T) {
	links := []AdapterView{
		{ID: "A", Address: "127.0.0.1", IfIndex: 1, SourceIPv6: "::1", IPv6IfIndex: 1},
		{ID: "B", Address: "127.0.0.2", IfIndex: 2},
	}
	for _, tc := range []struct {
		first, second string
		a, b          float64
		stable        bool
		want          string
	}{
		{"B", "B", .75, .85, true, "B"},
		{"B", "B", .75, .86, true, ""},
		{"A", "B", .7, .6, true, ""},
		{"A", "A", .7, .6, false, ""},
		{"A", "A", 1.1, .6, true, ""},
		{"A", "A", 0, .6, true, ""},
		{"", "", .8, .8, true, ""},
	} {
		if got := fasterSingleLink(links, [2]string{tc.first, tc.second}, [2]float64{tc.a, tc.b}, tc.stable); got != tc.want {
			t.Fatalf("suggested %q for %+v", got, tc)
		}
	}
	links[1] = AdapterView{ID: "B", SourceIPv6: "2001:db8::2", IPv6IfIndex: 2}
	if got := fasterSingleLink(links, [2]string{"A", "A"}, [2]float64{.6, .7}, true); got != "" {
		t.Fatal("IPv6 comparison suggested an IPv4 download")
	}
	if got := fasterSingleLink(links, [2]string{"B", "B"}, [2]float64{.6, .7}, true); got != "B" {
		t.Fatal("missing IPv6-only winner")
	}
}
