package proxy

import "time"

const refillWindows = 4

// Compare adjacent allocations under sustained demand. Only a natural
// arrival can replace the second stream on a crowded link. Keep one stream
// on that link so the scheduler can still observe changes in either path.
type refillTrial struct {
	fast               int
	total              int
	fastRate, peerRate float64
	sum                float64
	windows            int
	stopped            bool
}

func (a *adaptiveAllocation) observeRefill(now time.Time, elapsed time.Duration) {
	e := &a.elastic
	t := &e.refill
	if len(a.keys) != 2 || !e.ready || e.disableStartup || elapsed <= 0 || elapsed > 2*time.Second || now.Before(a.cooldownUntil) {
		*t = refillTrial{}
		return
	}
	if t.stopped {
		return
	}

	i := t.fast
	if t.total == 0 && e.samples[1].rate > e.samples[0].rate {
		i = 1
	}
	fast, peer := e.samples[i], e.samples[1-i]
	if !fast.last.Equal(now) || !peer.last.Equal(now) {
		t.stopped = t.total != 0
		return
	}
	left, right := a.slots[i], a.slots[1-i]
	total := left.open + right.open
	rate := float64(left.bytes+right.bytes) / elapsed.Seconds()

	if t.total == 0 {
		// Two rounds of arrivals in the current five-sample window keep
		// the cost of a failed trial bounded for rotating downloads. Leave
		// the high-concurrency recovery slots in elasticChoice alone.
		if a.state != "adapting" || a.slotSamples < 4 || a.allocations < 2*total ||
			right.open != 2 || left.open < 2 || left.open >= 10 {
			return
		}
		// The fast path still delivers close to its single-stream peak
		// per slot. The peer supports one such stream, but two share it.
		perFlow := fast.rate / float64(left.open)
		if perFlow < .9*fast.peak || peer.rate < perFlow ||
			peer.rate/2 > .85*perFlow || rate < .9*(fast.rate+peer.rate) {
			return
		}
		*t = refillTrial{fast: i, total: total, fastRate: fast.rate, peerRate: peer.rate}
		return
	}
	// Abandon the comparison if demand or path conditions changed.
	// A new burst may try again after the readiness gate resets.
	if total != t.total || fast.rate < .9*t.fastRate || peer.rate > 1.1*t.peerRate ||
		float64(left.bytes)/elapsed.Seconds() < .8*t.fastRate {
		t.stopped = true
		return
	}
	if right.open == 1 && t.windows < refillWindows {
		t.sum += rate
		t.windows++
	}
}

func (t *refillTrial) gained() bool {
	return t.windows == refillWindows && t.sum >= refillWindows*1.02*(t.fastRate+t.peerRate)
}

func (a *adaptiveAllocation) refillChoice() (int, bool) {
	t := &a.elastic.refill
	if t.total == 0 || t.stopped {
		return 0, false
	}
	i := t.fast
	fast, peer := a.slots[i].open, a.slots[1-i].open
	if fast+peer+1 > t.total || peer != 1 || fast == 0 {
		return 0, false
	}
	// Restore the original split unless the aggregate gain clears the
	// noise margin. Concurrent reservations already count toward the split.
	if t.windows == refillWindows && !t.gained() {
		return 1 - i, fast == t.total-2
	}
	return i, true
}
