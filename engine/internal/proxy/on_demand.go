package proxy

import (
	"sync"
	"time"
)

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

// The link byte counter gives each successful write a position in delivery
// order. A stream's span minus its own payload is exactly the number of other
// bytes delivered between its writes. Socket lifetimes can overlap even when
// the actual downloads are serial. Only allocate this on demand-enabled TCP.
type demandProgress struct {
	mu         sync.Mutex
	first, end uint64
}

func (l *performanceLease) recordDownload(n uint64) {
	d := l.progress
	if d == nil {
		l.bytes.Add(n)
		l.link.bytes.Add(n)
		return
	}
	// The reader takes the same per-stream lock at sample/close. Never
	// acquire a scheduler or performance-table lock on the write path.
	d.mu.Lock()
	end := l.link.bytes.Add(n)
	if d.end == 0 {
		d.first = end - n
	}
	d.end = end
	l.bytes.Add(n)
	d.mu.Unlock()
}

// The caller holds performanceTable.mu. Cut this stream's interval exactly
// once, including streams that close between samples.
func (l *performanceLease) takeDownload() (uint64, bool) {
	d := l.progress
	if d == nil {
		return l.bytes.Load(), false
	}
	d.mu.Lock()
	b, span := l.bytes.Load(), d.end-d.first
	d.first, d.end = 0, 0
	d.mu.Unlock()
	n := b - l.lastBytes
	return b, span >= n && span-n >= n/10
}

// Count only interleaved streams towards admission. Serial transfers still
// inform the capacity estimate but cannot inflate a small parallel download.
type demandWindow struct {
	flows          int
	bytes, largest uint64
	total          uint64
}

func (w *demandWindow) add(n uint64, interleaved bool) {
	w.total += n
	if !interleaved {
		return
	}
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
	previousTotal  float64
	previousFlows  int
	steady, high   int
	crowded        bool
}

func (d *downloadDemand) observe(now time.Time, dt time.Duration, w demandWindow, blocked bool, reference float64) {
	if !now.Before(d.peakUntil) {
		d.peak = 0
	}
	if dt < time.Second/2 || dt > 2*time.Second || blocked || w.total == 0 {
		// The next idle or locally blocked tick closes admission immediately.
		// Established connections keep their binding.
		*d = downloadDemand{peak: d.peak, peakUntil: d.peakUntil}
		return
	}
	total := float64(w.total) / dt.Seconds()
	rate := float64(w.bytes) / dt.Seconds()
	previous, flows := d.previous, d.previousFlows
	d.previous, d.previousFlows = rate, w.flows
	// Two windows keep an isolated burst from suppressing later demand.
	if sustained := min(total, d.previousTotal); sustained > 0 && sustained >= d.peak {
		d.peak, d.peakUntil = sustained, now.Add(45*time.Second)
	}
	d.previousTotal = total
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
