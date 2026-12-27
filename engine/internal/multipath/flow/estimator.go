package flow

import (
	"math"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Selection affects only new assignments. Loss recovery always remains
// inside this session's authorized live paths.
type Selection string

const (
	Balanced Selection = "balanced"
	Earliest Selection = "eta"

	minSampleBytes = 32 << 10
)

// estimator uses each path's own arrival feedback. Cumulative TCP delivery
// can pause for a missing earlier block on a completely different path.
// All times are measured on the sender. No synchronized wall clock needed.
type estimator struct {
	assigned, arrived, baseBytes uint64
	since                        time.Time
	burstStart                   time.Time
	burstBase                    uint64
	backlogged                   bool    // enough work throughout the sample
	rate                         float64 // bytes/s
	rtt, deviation               time.Duration
	cap                          int64
}

func (e *estimator) assign(size uint64, at time.Time, adaptive bool) {
	if adaptive && e.cap == 0 && e.assigned == e.arrived {
		e.burstStart, e.burstBase = at, e.assigned
	}
	e.assigned += size
}

func (e *estimator) start(rtt time.Duration, cap int64) {
	e.rtt = max(rtt, time.Millisecond)
	e.cap = cap
	// A conservative prior, only used until the path reports delivery.
	e.rate = 2.5e6
	if cap > 0 {
		e.rate = min(e.rate, float64(cap))
	}
}

func (e *estimator) beginSample(now time.Time) {
	e.baseBytes = e.arrived
	e.backlogged = e.assigned-e.arrived >= minSampleBytes
	e.since = now
	if e.assigned == e.arrived {
		// The next arrival after draining starts a new clock. We do not
		// know when the source will have more work for this path.
		e.since = time.Time{}
	}
}

func (e *estimator) feedback(now time.Time, offset uint64, rtt, dev time.Duration) error {
	if offset < e.arrived || offset > e.assigned {
		return wire.ErrProtocol
	}
	if rtt > 0 {
		e.rtt = rtt
	}
	e.deviation = dev
	e.arrived = offset
	if offset == e.assigned && !e.burstStart.IsZero() {
		// A recovered link may drain every assignment before the usual
		// feedback window opens. Time from the first write through the
		// final receipt includes the RTT, so this is a lower bound only.
		n := offset - e.burstBase
		if n >= minSampleBytes && (e.since.IsZero() || now.Sub(e.since) < max(100*time.Millisecond, e.rtt)) {
			span := max(now.Sub(e.burstStart), e.rtt, 10*time.Millisecond)
			e.rate = max(e.rate, min(2*e.rate, float64(n)/span.Seconds()))
		}
		e.burstStart = time.Time{}
	}
	if e.since.IsZero() {
		e.beginSample(now)
		return nil
	}
	pending := e.assigned - offset
	e.backlogged = e.backlogged && pending >= minSampleBytes
	span := now.Sub(e.since)
	if span < max(100*time.Millisecond, e.rtt) {
		if pending == 0 {
			e.beginSample(now)
		}
		return nil
	}
	n := offset - e.baseBytes
	// A slow link may deliver less than two DATA frames per heartbeat.
	// Keep its clock running across snapshots, including repeated offsets,
	// without lowering the byte threshold or timing sparse application data.
	if n < minSampleBytes && e.backlogged {
		return nil
	}
	if n >= minSampleBytes {
		observed := float64(n) / span.Seconds()
		// Increase quickly on a clean capacity sample. A fall only counts when
		// there is queued work and TCP consumption is not limiting the source.
		if observed >= e.rate {
			e.rate = 0.3*e.rate + 0.7*observed
		} else if e.backlogged && pending >= n/4 {
			// When capacity falls sharply, leaving the old rate in place
			// for several RTTs creates long gaps in the ordered stream.
			gain := 0.3
			if observed < e.rate/2 && pending >= n {
				gain = 0.65
			}
			e.rate += gain * (observed - e.rate)
		}
		e.rate = math.Max(8192, e.rate)
		if e.cap > 0 {
			e.rate = min(e.rate, float64(e.cap))
		}
	}
	e.beginSample(now)
	return nil
}

// Do not enqueue an entire application window on a single slow path.
// Count just the excess over a round trip as queued serialization work.
// The floor allows new paths to ramp up even when feedback is sparse.
func (e *estimator) cost(size int) (delay time.Duration, full bool) {
	outstanding := float64(e.assigned - e.arrived)
	bdp := e.rate * (e.rtt + 10*time.Millisecond).Seconds()
	limit := min(float64(3*wire.Window/4), max(128<<10, 1.10*bdp+32*1024))
	queued := max(0, outstanding-bdp)
	dt := time.Duration(float64(time.Second) * (queued + float64(size)) / e.rate)
	return e.rtt/2 + e.deviation + dt, outstanding >= limit
}

// The normal ETA model treats the first bandwidth-delay product as free.
// On a fresh path this can put a whole burst on the first low-RTT socket.
// Charge a fractional cost inside that window so a second usable path can
// start carrying data before the first queue is saturated.
func (e *estimator) adaptiveCost(size int) (time.Duration, bool) {
	delay, full := e.cost(size)
	outstanding := float64(e.assigned - e.arrived)
	// The normal 128 KiB startup floor is over a second of work at
	// 1 Mbit/s. Once a path slows, leave room for one bandwidth-delay
	// product and a short queue, with enough payload to keep sampling.
	limit := max(float64(minSampleBytes+size), e.rate*(e.rtt+100*time.Millisecond).Seconds())
	full = full || outstanding >= limit
	flight := time.Duration(outstanding / e.rate * float64(time.Second))
	return delay + min(flight, e.rtt+10*time.Millisecond)/2, full
}

// Interactive traffic favors RTT over a long pipeline. Keep the queue
// near one bandwidth-delay product and allow a small dispatch burst.
func (e *estimator) latencyCost(size int) (time.Duration, bool) {
	delay, full := e.cost(size)
	outstanding := float64(e.assigned - e.arrived)
	limit := max(float64(4*size), e.rate*(e.rtt+15*time.Millisecond).Seconds())
	return delay + e.rtt + 2*e.deviation, full || outstanding >= limit
}
