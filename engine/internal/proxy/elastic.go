package proxy

import "time"

// elasticAllocation learns only from payload of full-pool TCP leases. It
// never consults advertised link speeds or changes existing connections.
// All accesses are serialized by performanceTable.mu.
type elasticAllocation struct {
	refill         refillTrial
	disableStartup bool
	reuseRecent    bool
	resuming       bool
	resumed        int
	samples        []elasticSample
	reversal       [2]time.Duration
	ready          bool
	warm           bool
	updated        time.Time
	lastDemand     time.Time
}

type elasticSample struct {
	rate     float64
	peak     float64
	parallel int
	last     time.Time
	windows  int
}

func adaptiveStrategy(strategy string) bool {
	return strategy == StrategyAdaptive || strategy == StrategyElastic
}

// A delayed sample following sleep is not a throughput measurement.
func (e *elasticAllocation) usable(now time.Time) bool {
	return e.warm && !now.Before(e.updated) && now.Sub(e.updated) <= 2*time.Second
}

// Compare both unfiltered delivery windows before smoothing either one.
// Rebase only on a sustained crossover with continuing demand on the old
// path. A common slowdown or a freed slot does not prove a reversal.
func (a *adaptiveAllocation) observeReversal(links map[bindingKey]*linkPerformance, now time.Time, elapsed time.Duration) {
	e := &a.elastic
	if len(e.samples) != 2 || e.disableStartup || elapsed <= 0 || elapsed > 2*time.Second || now.Before(a.cooldownUntil) {
		e.reversal = [2]time.Duration{}
		if a.burst != nil {
			a.burst.weakFor = 0
		}
		return
	}
	if b := a.burst; b != nil && b.verified {
		b.observePreference(a, links, now, elapsed)
	}
	for i, x := range e.samples {
		j := 1 - i
		y := e.samples[j]
		old, other := a.slots[i], a.slots[j]
		l, r := links[a.keys[i]], links[a.keys[j]]
		oldRate, peerRate := float64(old.bytes)/elapsed.Seconds(), float64(other.bytes)/elapsed.Seconds()
		// One stream on a recovering link may already outpace each of
		// several congested streams without beating their combined rate.
		// After a successful refill trial the peer may be at its per-flow
		// ceiling already. Require it to hold that rate during the drop.
		trial := &e.refill
		shifted := trial.fast == i && old.open == trial.total-1 && other.open == 1 &&
			trial.gained() && (!trial.stopped || e.reversal[i] > 0)
		singleGain := other.open == 1 && old.open >= 3 && peerRate >= 2*oldRate/float64(old.open) &&
			(peerRate >= 1.1*y.rate || shifted && peerRate >= .9*y.rate)
		crossover := peerRate >= 1.4*y.rate && peerRate >= oldRate
		// A completed chunk and its replacement can both appear in the
		// previous sample. A matching live split already proves demand.
		demand := shifted || old.open+old.completed >= max(2, x.parallel)
		if l == nil || r == nil || l.windowBlocked || r.windowBlocked ||
			x.windows < 4 || y.windows < 4 || now.Sub(x.last) > 2*time.Second || now.Sub(y.last) > 2*time.Second ||
			!demand || other.open+other.completed == 0 ||
			old.bytes < 64*1024 || other.bytes < 64*1024 ||
			oldRate > 0.5*x.rate || !crossover && !singleGain {
			e.reversal[i] = 0
			continue
		}
		e.reversal[i] += min(elapsed, time.Second)
		if e.reversal[i] >= 2*time.Second {
			e.samples[i].rate, e.samples[j].rate = oldRate, peerRate
			e.reversal = [2]time.Duration{}
			return
		}
	}
}

// Sample before sampleOccupancy clears the per-window counters. A link with
// no free work must not be mistaken for one with zero capacity. Retain a
// short, bounded estimate until a natural arrival can try that link again.
func (a *adaptiveAllocation) observeElastic(links map[bindingKey]*linkPerformance, now time.Time) {
	e := &a.elastic
	if e.samples == nil {
		e.samples = make([]elasticSample, len(a.keys))
	}
	elapsed := now.Sub(e.updated)
	if elapsed > 2*time.Second || elapsed < 0 {
		e.resuming = false
		clear(e.samples)
	}
	e.warm = true
	e.ready = true
	a.observeResponses(links, now, elapsed)
	a.observeReversal(links, now, elapsed)
	e.updated = now
	active := 0
	previous, resume := e.recentFast(now)

	for i, k := range a.keys {
		l, s, x := links[k], &a.slots[i], &e.samples[i]
		if l == nil || l.windowBlocked || now.Sub(x.last) > 6*time.Minute {
			*x = elasticSample{}
		}
		if l == nil || l.windowBlocked {
			e.warm = false
			e.ready = false
			continue
		}
		if s.bytes >= 64*1024 && s.open+s.completed > 0 {
			// Only the full-pool bytes count, even when explicit channels
			// and constrained dials share the same physical interface.
			rate := float64(s.bytes)
			if elapsed > 0 && elapsed <= 2*time.Second {
				rate /= elapsed.Seconds()
			}
			// A changed path may have the same interface identity. Relearn this
			// path on the first weak sample of a resumed burst.
			if e.resuming && resume && previous == i && rate < x.peak*0.4 {
				*x = elasticSample{}
			}
			if x.windows == 0 || now.Sub(x.last) > 3*time.Second {
				x.rate = rate
			} else {
				x.rate += 0.25 * (rate - x.rate)
			}
			x.parallel = s.open + s.completed
			x.peak = max(x.peak*0.997, rate/float64(x.parallel))
			x.windows = min(x.windows+1, 10)
			x.last = now
			active += s.open + s.completed
		}
		if x.windows == 0 {
			e.warm = false
		}
		if x.windows < 3 {
			e.ready = false
		}
	}
	e.resuming = false

	if active < 2 {
		e.warm = false
		if now.Sub(e.lastDemand) > 3*time.Second {
			_, recent := e.recentFast(now)
			e.resuming = active == 0 && recent && e.resumed < 4
			if !e.resuming {
				clear(e.samples)
			}
		}
	} else {
		e.resumed = 0
		e.lastDemand = now
	}
	if active < 2 || now.Sub(a.started) < 4*time.Second {
		e.ready = false
	}
	a.observeRefill(now, elapsed)
}

// Optional, process-local hint for a new burst, never for a cold start.
// Require several independent samples on both bindings and a large gap
// between one stream on the faster path and the ENTIRE slower path.
func (e *elasticAllocation) recentFast(now time.Time) (int, bool) {
	if !e.reuseRecent || len(e.samples) != 2 || now.Before(e.lastDemand) || now.Sub(e.lastDemand) > time.Minute {
		return 0, false
	}
	fast := 0
	if e.samples[1].rate > e.samples[0].rate {
		fast = 1
	}
	x, y := e.samples[fast], e.samples[1-fast]
	return fast, x.windows >= 3 && y.windows >= 3 && x.peak > 6*y.rate && now.Sub(y.last) < 2*time.Minute && now.Sub(x.last) < time.Minute
}

// Refill one slot at a time. The score estimates the delivery per stream
// after this reservation. Reservations include dials still in flight.
func (a *adaptiveAllocation) elasticChoice(legacy Adapter, candidates []Adapter, now time.Time) (Adapter, bool) {
	if now.Before(a.cooldownUntil) {
		return legacy, false
	}
	e := &a.elastic
	if e.resuming && e.resumed < 4 && !now.Before(e.updated) && now.Sub(e.updated) <= 2*time.Second {
		if fast, ok := e.recentFast(now); ok && a.slots[fast].open < 4 && a.slots[1-fast].open == 0 {
			return candidates[fast], true
		}
	}
	if !e.usable(now) {
		return legacy, false
	}
	if i, ok := a.refillChoice(); ok {
		return candidates[i], true
	}
	fastest := 0.0
	for _, s := range a.elastic.samples {
		fastest = max(fastest, s.rate)
	}
	best := legacy
	bestScore := 0.0
	for i, x := range a.elastic.samples {
		// Retrying a very slow link can strand a large block. Back off in
		// proportion to the last measured gap, capped at five minutes.
		retry := time.Duration(min(10.0, max(1.0, fastest/x.rate)) * float64(30*time.Second))
		if now.Sub(x.last) > retry && a.slots[i].open == 0 {
			return candidates[i], true
		}
		score := x.rate / float64(a.slots[i].open+1)

		// A single busy stream may be capped by the application. Allow
		// a second until its measured per-stream yield falls.
		if a.slots[i].open == 1 && (x.parallel == 1 || x.rate > 1.15*x.peak && fastest > 2*x.rate) && x.rate > 0.9*x.peak {
			// A multi-stream sample already includes the second stream.
			// Discount its bonus, except with highly skewed total loads
			// where the other path already serves many more transfers.
			score = x.rate * 0.60
			if x.parallel == 1 || fastest > 5*x.rate {
				score = x.rate * 0.70
			}
		}
		// If two streams have already shared a moderately slower
		// link, allow a little room for measurement noise before
		// filling its second slot again.
		if !e.disableStartup && len(e.samples) == 2 && a.slots[i].open == 1 && x.parallel > 1 && fastest > x.rate*1.3 && fastest < 2*x.rate {
			score = x.rate * 0.45
		}
		// When many streams are already sharing a saturated link, keep
		// up to two slots on the other path to detect a speed reversal.
		// Do not take a slot from lightly loaded, per-stream-capped work.
		if !e.disableStartup && e.ready && len(e.samples) == 2 && a.slots[i].open < 2 {
			other, open := e.samples[1-i], a.slots[1-i].open
			if open >= 10 && other.rate > 3*x.rate && other.rate < 0.95*other.peak*float64(open) {
				return candidates[i], true
			}
		}
		// Saturation alone shouldn't force a large chunk onto a path
		// delivering under a tenth of one stream. Timed retries above
		// still test for recovery.
		if a.elastic.ready && a.slots[i].open == 0 {
			for j, y := range a.elastic.samples {
				if j != i && a.slots[j].open >= 2 && x.rate >= 0.1*y.peak && y.rate < 0.80*y.peak*float64(a.slots[j].open) {
					return candidates[i], true
				}
			}
		}
		// Do not undo the first burst's single slow reservation just
		// because the regular measurement windows are still warming up.
		if !e.disableStartup && !a.elastic.ready && len(e.samples) == 2 && e.samples[1-i].rate > 4*x.rate && a.slots[i].open >= 1 {
			continue
		}
		if !a.elastic.ready {
			score = 1 / float64(a.slots[i].open+1)
		}
		if score > bestScore || score == bestScore && candidates[i].Name == legacy.Name {
			best = candidates[i]
			bestScore = score
		}
	}
	return best, true
}
