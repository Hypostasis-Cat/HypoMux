package flow

import "time"

// Degradation is advisory. Only the owner of this generation may replace it.
type Degradation struct {
	Generation uint32
	Delay      time.Duration
}

type pathHealth struct {
	since       time.Time
	bytes, last uint64
	samples     int
}

// Quarantine a silent path before the hard disconnect timer. Require
// recent evidence on an alternate path, so a sleeping machine or delayed
// event loop cannot start a full-window retransmission on every slot.
// Returning echoes bring the original generation back without redialing.
func (b *bridge) reviewLiveness(now time.Time) {
	fresh := false
	for _, l := range b.paths {
		if l != nil && now.Sub(l.lastEcho) <= max(2*heartbeat, l.estimate.rtt+heartbeat) {
			fresh = true
			break
		}
	}
	for _, l := range b.paths {
		if l == nil {
			continue
		}
		age := now.Sub(l.lastEcho)
		if l.suspect {
			if age <= max(2*heartbeat, l.estimate.rtt+heartbeat) || b.active() == 1 {
				l.suspect = false
			}
			continue
		}
		if fresh && age > max(350*time.Millisecond, 3*l.estimate.rtt+4*l.estimate.deviation+heartbeat) {
			l.suspect = true
			b.tx.lost(l.Index)
		}
	}
}

// Evaluate both traffic directions on this slot. Do not probe idle sockets,
// a single delayed SYNC, or a naturally high but stable RTT.
func (h *pathHealth) sustained(now time.Time, delay, base time.Duration, bytes uint64) bool {
	prev := h.last
	h.last = bytes
	if bytes <= prev || delay < max(320*time.Millisecond, 2*base+heartbeat) {
		h.since = time.Time{}
		return false
	}
	if h.since.IsZero() {
		h.since, h.bytes, h.samples = now, prev, 0
	}
	h.samples++
	if h.samples < 3 || now.Sub(h.since) < time.Second || bytes-h.bytes < 64<<10 {
		return false
	}
	h.since = time.Time{}
	return true
}
