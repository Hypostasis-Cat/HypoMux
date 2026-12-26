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
	backlogged                   bool    // enough work throughout the sample
	rate                         float64 // bytes/s
	rtt, deviation               time.Duration
	cap                          int64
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
			e.rate = 0.7*e.rate + 0.3*observed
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
