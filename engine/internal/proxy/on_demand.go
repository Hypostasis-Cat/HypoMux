package proxy

import "time"

// Only servers with on-demand links need per-sample demand accounting.
// The reference is independent of elastic startup sampling.
func demandReferences(links map[string]LinkRule) map[string]float64 {
	var rates map[string]float64
	for _, rule := range links {
		if rule.Role == "busy" {
			rates = make(map[string]float64)
			break
		}
	}
	if rates != nil {
		for name, rule := range links {
			if rule.Role == "always" && rule.ReferenceMbps > 0 {
				rates[name] = float64(rule.ReferenceMbps) * 125000
			}
		}
	}
	return rates
}

// Track only transferred bytes. Pending dials and idle keep-alives have
// reservations but provide no evidence for spending a metered link.
type demandWindow struct {
	flows          int
	bytes, largest uint64
}

func (w *demandWindow) add(n uint64) {
	w.flows++
	w.bytes += n
	w.largest = max(w.largest, n)
}

// All rates are bytes/s. One state per binding, under performanceTable.mu.
type downloadDemand struct {
	busyUntil      time.Time
	completed      demandWindow
	peakUntil      time.Time
	peak, previous float64
	previousFlows  int
	steady, high   int
	crowded        bool
}

func (d *downloadDemand) observe(now time.Time, dt time.Duration, w demandWindow, blocked bool, reference float64) {
	if !now.Before(d.peakUntil) {
		d.peak = 0
	}
	if dt < time.Second/2 || dt > 2*time.Second || blocked || w.bytes == 0 {
		// The next idle or locally blocked tick closes admission immediately.
		// Established connections keep their binding.
		*d = downloadDemand{peak: d.peak, peakUntil: d.peakUntil}
		return
	}
	rate := float64(w.bytes) / dt.Seconds()
	previous, flows := d.previous, d.previousFlows
	d.previous, d.previousFlows = rate, w.flows
	// Two windows keep an isolated burst from suppressing later demand.
	if sustained := min(rate, previous); sustained > 0 && sustained >= d.peak {
		d.peak, d.peakUntil = sustained, now.Add(45*time.Second)
	}
	// A second trickle alongside one large transfer is not parallel demand.
	if w.flows < 2 || rate < 256<<10 || w.bytes-w.largest < w.bytes/10 {
		d.steady, d.high, d.crowded = 0, 0, false
		return
	}
	if d.steady == 0 || rate > previous*1.15 || rate < previous*.8 {
		d.steady, d.crowded = 1, false
	} else {
		d.steady = min(d.steady+1, 3)
		// More workers without appreciable growth suggest a bottleneck
		// even when the supplied estimate is currently too optimistic.
		if w.flows > flows && flows >= 2 {
			d.crowded = true
		}
	}
	// Optional user rates are estimates, never hard speed caps. A link
	// that has already sustained higher throughput has room to spare.
	capacity := max(reference, d.peak)
	if reference > 0 && rate >= .75*capacity {
		d.high = min(2, d.high+1)
	} else {
		d.high = 0
	}
	saturated := d.high >= 2
	if reference == 0 {
		saturated = d.steady >= 3 && rate >= 1<<20 && rate >= .65*capacity
	}
	if d.crowded && d.steady >= 3 && w.flows >= 3 && rate >= .3*capacity {
		saturated = true
	}
	// Allow one partial window while a download reallocates its next
	// ranges. Two low windows or one idle window retire the helper.
	if saturated || now.Before(d.busyUntil) && rate >= .55*capacity {
		d.busyUntil = now.Add(2 * time.Second)
	}
}
