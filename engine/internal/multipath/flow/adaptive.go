package flow

import (
	"math/bits"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Adaptive compares useful, ordered delivery of existing application bytes.
// No probe traffic or new connections. A decision belongs to one direction
// and one set of live path generations, never to a node or NIC globally.
const Adaptive Selection = "adaptive"

type AdaptiveStats struct {
	State      string  `json:"state"`
	Strategy   string  `json:"strategy"`
	Primary    int     `json:"primary"` // one-based, zero when no preferred path
	SingleMbps float64 `json:"single_mbps"`
	JointMbps  float64 `json:"joint_mbps"`
	Rounds     int     `json:"rounds"`
}

type deliverySample struct {
	live            uint8
	rtt             [wire.MaxPaths]time.Duration
	committed       [wire.MaxPaths]uint64
	acked, assigned uint64
	queued          bool
	nodeRate        int64 // known shared node payload budget in bytes/sec, if any
	pace            time.Duration
}

type adaptation struct {
	result AdaptiveStats
	live   uint8
	// mask is zero for normal ETA scheduling, a single bit during a solo
	// window or primary mode, and all live paths for a joint comparison.
	mask, remaining                                    uint8
	phaseStart, sampleStart, lastTick, lastAck, review time.Time
	boundary, acked                                    uint64
	baseline                                           [wire.MaxPaths]uint64
	jointStart                                         [wire.MaxPaths]float64
	pressure                                           time.Duration
	solo                                               [wire.MaxPaths]float64
	pressured, capped                                  uint8
	first                                              string
	monitorStart                                       time.Time
	monitorBytes                                       uint64
	warmUntil                                          time.Time
	rampStart                                          time.Time
	rampBytes                                          uint64
	rampRate                                           float64
}

func (a *adaptation) reset(now time.Time, s deliverySample) {
	*a = adaptation{live: s.live, acked: s.acked, lastAck: now, lastTick: now,
		monitorStart: now, monitorBytes: s.acked, baseline: s.committed,
		rampStart: now, rampBytes: s.acked,
		result: AdaptiveStats{State: "unknown", Strategy: "multi"}}
	if bits.OnesCount8(s.live) == 1 {
		a.result = AdaptiveStats{State: "single", Strategy: "single", Primary: bits.TrailingZeros8(s.live) + 1}
	}
}

func (s deliverySample) nearCap(rate float64) bool {
	return s.nodeRate > 0 && rate >= 0.85*float64(s.nodeRate) && rate <= 1.15*float64(s.nodeRate)
}

// Keep normal scheduling until there is sustained demand. In primary mode
// keep monitoring even during cooldown: a trickle of ACKs is not enough to
// justify keeping the second path idle if the preferred path slows down.
func (a *adaptation) ready(now time.Time, dt time.Duration, s deliverySample) bool {
	if a.first != "" {
		return true
	}
	if s.queued {
		a.pressure += dt
	}
	elapsed := now.Sub(a.monitorStart)
	primary := a.result.Strategy == "primary"
	if elapsed < 250*time.Millisecond || !a.review.IsZero() && elapsed < time.Second {
		return false
	}
	// An early solo calibration can occupy almost the whole of a short
	// transfer. Let a busy sender learn per-path rates with both queues
	// open first. This deferral is bounded and resets with the path set.
	if a.result.Rounds == 0 && a.warmUntil.IsZero() && s.pace == 0 &&
		(s.assigned > s.acked+64<<10 || s.acked-a.monitorBytes >= 256<<10 ||
			s.nodeRate == 0 && s.acked-a.monitorBytes >= uint64(bits.OnesCount8(s.live))*(64<<10) && a.pressure >= elapsed/3) {
		a.warmUntil = a.monitorStart.Add(2 * time.Second)
	}
	// A socket still in slow start is an invalid single-path baseline.
	// Compare adjacent one-second windows of ordered delivery before taking
	// the other socket out of service. A growth pulse buys two more
	// seconds of joint scheduling, with a hard cap on passive observation.
	// Allow a slightly short window at the boundary if a prior tick was late.
	if span := now.Sub(a.rampStart); (span >= time.Second || span >= 800*time.Millisecond && !now.Before(a.warmUntil)) && a.result.Rounds == 0 &&
		s.pace == 0 && s.nodeRate == 0 && !a.warmUntil.IsZero() && elapsed < 10*time.Second {
		rate := float64(s.acked-a.rampBytes) / span.Seconds()
		if a.rampRate > 0 && rate >= 1.20*a.rampRate && rate >= 256<<10 &&
			(a.pressure >= elapsed/3 || s.assigned > s.acked+64<<10) {
			a.warmUntil = a.monitorStart.Add(min(elapsed+2*time.Second, 10*time.Second))
		}
		a.rampStart, a.rampBytes, a.rampRate = now, s.acked, rate
	}
	if now.Before(a.warmUntil) {
		return false
	}
	bytes := s.acked - a.monitorBytes
	rate := float64(bytes) / elapsed.Seconds()
	queued := a.pressure >= elapsed/3
	// Apply the joint comparison's contribution threshold to normal ETA
	// delivery. A cumulative ACK can release an entire out-of-order burst,
	// so collect at least a second before trusting a skewed distribution.
	contributors := 0
	for i, n := range s.committed {
		if s.live&(1<<i) != 0 && n > a.baseline[i] && n-a.baseline[i] >= bytes/12 {
			contributors++
		}
	}
	skewed := !primary && queued && !s.nearCap(rate) && contributors < bits.OnesCount8(s.live)
	if skewed && (elapsed < time.Second || bytes < 64<<10) {
		return false
	}
	a.monitorStart, a.monitorBytes, a.pressure = now, s.acked, 0
	a.baseline = s.committed
	if primary && queued && rate*8/1e6 < .55*a.result.SingleMbps {
		a.reset(now, s)
		a.review = now.Add(5 * time.Second)
		return false
	}
	// A busy long-lived flow can confirm its earlier joint gain without
	// taking every link out of service in turn. Require sustained loss of
	// that gain before paying for a new comparison.
	if a.result.State == "independent" && contributors >= 2 &&
		rate*8/1e6 >= max(1.12*a.result.SingleMbps, .80*a.result.JointMbps) {
		a.review = now.Add(3 * time.Second)
		return false
	}
	if now.Before(a.review) || s.acked < 64<<10 || bytes == 0 {
		return false
	}
	if !queued && !s.nearCap(rate) {
		a.result.State, a.result.Strategy, a.result.Primary = "limited", "multi", 0
		a.mask = 0
		return false
	}
	if skewed {
		// Forcing the whole stream onto a very weak link is expensive.
		// Leave every queue open and recheck actual contributions instead.
		a.result.State = "unknown"
		a.review = now.Add(2 * time.Second)
		return false
	}
	return true
}

func (b *bridge) observePaths(now time.Time) {
	var s deliverySample
	for i, l := range b.paths {
		if l == nil || l.suspect {
			continue
		}
		s.live |= 1 << i
		s.rtt[i] = l.estimate.rtt + 2*l.estimate.deviation
		if rate := b.opts.Rate[i]; rate > 0 {
			s.pace = max(s.pace, time.Duration(int64(b.opts.Chunk)*int64(time.Second)/rate))
		}
	}
	if b.server && b.opts.ReadLimit != nil {
		s.nodeRate = b.opts.ReadLimit.rate
	}
	s.committed, s.acked, s.assigned = b.tx.peer, b.tx.acked, b.tx.dispatched
	s.queued = b.tx.pending() != nil || !b.tx.credit(b.opts.Chunk) && !b.tx.fin
	previous := b.adapt.mask
	b.adapt.observe(now, s)
	if b.adapt.mask != previous && b.adapt.mask == s.live {
		for i, l := range b.paths {
			if l != nil {
				b.adapt.jointStart[i] = l.service
			}
		}
	}
}

func (a *adaptation) start(now time.Time, s deliverySample, mask uint8) {
	a.phaseStart = now
	a.boundary = s.assigned
	a.mask = mask
	a.sampleStart = time.Time{}
	a.pressure = 0
}

func (a *adaptation) next(now time.Time, s deliverySample) {
	if a.remaining == 0 {
		a.start(now, s, a.live)
		return
	}
	// Alternate single-path order to reduce start-up and time-order bias.
	i := bits.TrailingZeros8(a.remaining)
	if a.result.Rounds%2 != 0 {
		i = 7 - bits.LeadingZeros8(a.remaining)
	}
	a.remaining &^= 1 << i
	a.start(now, s, 1<<i)
}

func (a *adaptation) observe(now time.Time, s deliverySample) {
	if a.live != s.live || a.lastTick.IsZero() {
		a.reset(now, s)
		return
	}
	dt := now.Sub(a.lastTick)
	a.lastTick = now
	if bits.OnesCount8(s.live) < 2 || dt <= 0 {
		return
	}
	var rtt time.Duration
	for _, d := range s.rtt {
		rtt = max(rtt, d)
	}
	if s.acked < a.acked {
		a.reset(now, s)
		return
	}
	if s.acked != a.acked {
		a.acked = s.acked
		a.lastAck = now
	}
	// A stall on the selected path must not pin new work to it. A long
	// application pause or suspended process also invalidates old evidence.
	if dt > time.Second || now.Sub(a.lastAck) > max(400*time.Millisecond, 3*rtt+2*s.pace) {
		if a.mask != 0 || a.result.Rounds > 0 || !a.phaseStart.IsZero() || a.pressure > 0 || a.result.State == "limited" {
			a.reset(now, s)
			a.review = now.Add(5 * time.Second)
		}
		return
	}
	if a.phaseStart.IsZero() {
		if !a.ready(now, dt, s) {
			return
		}
		a.result.State, a.result.Strategy, a.result.Primary = "unknown", "multi", 0
		a.remaining = a.live
		a.solo = [wire.MaxPaths]float64{}
		a.pressured, a.capped = 0, 0
		a.next(now, s)
		return
	}

	// Discard the bytes still in flight from the previous assignment.
	// Start from the first cumulative ACK past the old boundary; never
	// attribute a burst caused by closing the preceding hole to this slot.
	settle := max(120*time.Millisecond, min(600*time.Millisecond, 2*rtt), s.pace)
	if a.sampleStart.IsZero() {
		if now.Sub(a.phaseStart) < settle || s.acked < a.boundary {
			if now.Sub(a.phaseStart) > max(2*time.Second, 4*settle) {
				a.reset(now, s)
				a.review = now.Add(6 * time.Second)
			}
			return
		}
		a.sampleStart = now
		a.baseline = s.committed
		return
	}
	if s.queued {
		a.pressure += dt
	}
	elapsed := now.Sub(a.sampleStart)
	window := max(500*time.Millisecond, min(1500*time.Millisecond, 3*rtt), min(time.Second, 6*s.pace))
	if elapsed < window {
		return
	}
	var bytes uint64
	var delta [wire.MaxPaths]uint64
	for i, n := range s.committed {
		if n < a.baseline[i] {
			a.reset(now, s)
			return
		}
		if a.mask&(1<<i) != 0 {
			delta[i] = n - a.baseline[i]
			bytes += delta[i]
		}
	}
	if bytes < 16<<10 {
		if elapsed < 2*window {
			return
		}
		a.reset(now, s)
		a.review = now.Add(6 * time.Second)
		return
	}
	rate := float64(bytes) / elapsed.Seconds()
	queued := a.pressure >= elapsed/3
	nearCap := s.nearCap(rate)
	if a.mask != a.live {
		i := bits.TrailingZeros8(a.mask)
		a.solo[i] = rate
		if queued {
			a.pressured |= a.mask
		}
		if nearCap {
			a.capped |= a.mask
		}
		a.next(now, s)
		return
	}
	var joint [wire.MaxPaths]float64
	for i, n := range delta {
		joint[i] = float64(n) / elapsed.Seconds()
	}
	a.decide(now, s, rate, joint, queued, nearCap)
}

func (a *adaptation) decide(now time.Time, s deliverySample, joint float64, together [wire.MaxPaths]float64, queued, nearCap bool) {
	var best, total float64
	fastest := 0
	for i, rate := range a.solo {
		total += rate
		if rate > best {
			best, fastest = rate, i
		}
	}
	// Prefer the lower-latency path when the rates are within sample noise.
	primary := fastest
	contributors := 0
	comparable := true
	for i, rate := range a.solo {
		if a.live&(1<<i) == 0 {
			continue
		}
		if together[i] >= joint/12 {
			contributors++
		}
		// A much slower path can stall ordered delivery on otherwise
		// independent links. Require a drop on every comparable path.
		if rate < .72*best || together[i] > .85*rate || together[i] < joint/12 {
			comparable = false
		}
		if rate >= .94*best && s.rtt[i] < s.rtt[primary] {
			primary = i
		}
	}
	a.result.Rounds++
	a.result.SingleMbps = best * 8 / 1e6
	a.result.JointMbps = joint * 8 / 1e6
	demand := a.pressured|a.capped == a.live
	state := "unknown"
	switch {
	case !demand || (!queued && !nearCap):
		// A source-limited application can mimic a common ceiling.
		state = "limited"
	case contributors >= 2 && joint >= 1.22*best:
		state = "independent"
	case comparable && contributors >= 2 && joint <= 1.10*best && joint <= .72*total &&
		(nearCap && a.capped != 0 || queued && a.pressured == a.live):
		state = "shared"
	}
	a.mask = 0
	a.phaseStart = time.Time{}
	a.monitorStart, a.monitorBytes, a.pressure = now, s.acked, 0
	a.baseline = s.committed
	if a.first == "" && state != "limited" {
		a.first = state
		a.result.State, a.result.Strategy, a.result.Primary = "unknown", "multi", 0
		return
	}
	// Bound a review to a pair, even if the evidence keeps alternating.
	if a.first != "" && a.first != state && state != "limited" {
		state = "unknown"
	}
	a.first = ""
	a.result.State, a.result.Strategy, a.result.Primary = state, "multi", 0
	a.review = now.Add(18 * time.Second)
	if state == "independent" {
		a.review = now.Add(3 * time.Second)
	}
	if state == "shared" {
		a.result.Strategy, a.result.Primary = "primary", primary+1
		a.mask = 1 << primary
		a.review = now.Add(9 * time.Second)
	}
}
