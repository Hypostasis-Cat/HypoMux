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
