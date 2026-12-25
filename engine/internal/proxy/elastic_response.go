package proxy

import (
	"hash/maphash"
	"time"
)

const maxResponseTargets = 64

// A small amount of traffic to other services need not mask a stalled
// download. Keep the exception bounded independently of connection count.
const (
	responseBackgroundRate = 8 << 10
	maxBackgroundServices  = 4
)

// Only equality within this process matters. Never keep the destination
// string on long-lived leases or include it in telemetry.
var responseSeed = maphash.MakeSeed()

func responseKey(target string) uint64 { return maphash.String(responseSeed, target) }

type serviceBytes struct {
	key, bytes uint64
}

// One extra entry for the main download while it was still making progress.
type responseWindow struct {
	services [maxBackgroundServices + 1]serviceBytes
	total    uint64
	duration time.Duration
	count    int
	overflow bool
}

type responseBytes struct {
	current  responseWindow
	previous [2]responseWindow
}

// Called under performanceTable.mu at sample or close, never on each write.
// Retired leases only touch their original slot. Unattributed bytes remain
// in the independent link total, so the comparison below fails closed.
func (l *performanceLease) noteResponseBytes(n uint64) {
	if n == 0 || l.destination == 0 || !l.attached || l.slot == nil {
		return
	}
	if l.slot.responses == nil {
		l.slot.responses = new(responseBytes)
	}
	w := &l.slot.responses.current
	if w.overflow {
		return
	}
	w.total += n
	for i := 0; i < w.count; i++ {
		if w.services[i].key == l.destination {
			w.services[i].bytes += n
			return
		}
	}
	if w.count == len(w.services) {
		w.overflow = true
		return
	}
	w.services[w.count] = serviceBytes{l.destination, n}
	w.count++
}

// Advance on every sample, including empty ones. Only remember windows that
// reconcile exactly with the link and have a meaningful measurement period.
func (r *responseBytes) advance(link *linkPerformance) {
	r.previous[1] = r.previous[0]
	w := &r.current
	if link == nil || w.overflow || w.total != link.windowBytes || link.windowBlocked || link.uploaders > 0 ||
		link.windowDuration < time.Second/2 || link.windowDuration > 2*time.Second {
		r.previous[0] = responseWindow{}
	} else {
		w.duration = link.windowDuration
		r.previous[0] = *w
	}
	r.current = responseWindow{}
}

// Each current background service must have received bytes in this older
// window. Ignore unrelated bytes (including the original healthy download).
func (w *responseWindow) hadSmallBackground(services []serviceBytes) bool {
	if w.duration <= 0 || w.count < len(services) {
		return false
	}
	var total uint64
	for _, service := range services {
		var n uint64
		for _, old := range w.services[:w.count] {
			if old.key == service.key {
				n = old.bytes
				break
			}
		}
		if n == 0 {
			return false
		}
		total += n
	}
	return float64(total)/w.duration.Seconds() < responseBackgroundRate
}

func (r *responseBytes) rulesOutSilence(link *linkPerformance, target uint64) bool {
	if r == nil {
		return link.windowBytes != 0 || link.windowRate > 0
	}
	w := &r.current
	// Sampling the link and its streams is not atomic. A mismatch in either
	// direction cannot establish silence, even for a zero-byte link sample.
	if w.total != link.windowBytes || w.overflow || w.count > maxBackgroundServices || link.windowRate >= responseBackgroundRate {
		return true
	}
	services := w.services[:w.count]
	for _, service := range services {
		if service.key == target {
			return true
		}
	}
	// Preserve R12 for zero or one other service. A new mixture of activity
	// must never establish the exception in the same window as the stall.
	return len(services) > 1 && (!r.previous[0].hadSmallBackground(services) || !r.previous[1].hadSmallBackground(services))
}

// One observation per newly attached stream when its age crosses one second.
// A keep-alive, a pending dial and a bulk upload are not waiting downloads.
// sampleUpload has just read the relay's cumulative counter under table.mu.
func (l *performanceLease) awaitingReply(now time.Time, dt time.Duration) bool {
	age := now.Sub(l.started)
	return l.upload != nil && l.lastUpload > 0 && l.lastUpload <= 16<<10 &&
		age >= time.Second && age-dt < time.Second
}

// This history belongs to a single allocation generation. A guard requires
// recent concurrent delivery on BOTH bindings to the exact same service.
type responseHistory struct {
	received, waiting [2]int
	established       bool
	silent, quiet     int
	until, nextTry    time.Time
}

func (a *adaptiveAllocation) countResponse(l *performanceLease, delivered bool) {
	if l.destination == 0 || len(a.slots) != 2 {
		return
	}
	i := 0
	if l.slot == &a.slots[1] {
		i = 1
	} else if l.slot != &a.slots[0] {
		return // a still-open lease from a retired pair
	}
	r := a.responses[l.destination]
	if r == nil {
		if !delivered || len(a.responses) >= maxResponseTargets {
			return
		}
		if a.responses == nil {
			a.responses = make(map[uint64]*responseHistory)
		}
		r = new(responseHistory)
		a.responses[l.destination] = r
	}
	if delivered {
		r.received[i]++
	} else {
		r.waiting[i]++
	}
}

func (a *adaptiveAllocation) observeResponses(links map[bindingKey]*linkPerformance, now time.Time, elapsed time.Duration) {
	if len(a.responses) == 0 {
		return
	}
	x, y := links[a.keys[0]], links[a.keys[1]]
	if elapsed < time.Second/2 || elapsed > 2*time.Second || now.Before(a.cooldownUntil) ||
		x == nil || y == nil || x.windowBlocked || y.windowBlocked ||
		a.elastic.samples[0].windows < 3 || a.elastic.samples[1].windows < 3 {
		clear(a.responses)
		return
	}
	for key, r := range a.responses {
		received, waiting := r.received, r.waiting
		r.received, r.waiting = [2]int{}, [2]int{}
		if received[0] >= 2 && received[1] >= 2 {
			*r = responseHistory{established: true}
			continue
		}
		i := 0
		if received[0] >= 2 {
			i = 1
		}
		silent := links[a.keys[i]]
		// Even a single response byte for this target cancels the restriction.
		if received[1-i] < 2 || a.slots[i].responses.rulesOutSilence(silent, key) || silent.uploaders > 0 ||
			!r.established || r.quiet > 0 && r.silent != i {
			delete(a.responses, key)
			continue
		}
		if !r.until.IsZero() {
			if !now.Before(r.until) {
				delete(a.responses, key)
			} else if waiting[i] > 0 {
				// Only a new unanswered trial can extend the restriction.
				r.until = now.Add(4 * time.Second)
			}
			continue
		}
		// An arrival just after the first quiet tick reaches one second
		// of age at the THIRD tick. Count valid samples, not an exact
		// three-second deadline that can race the ticker by microseconds.
		r.silent, r.quiet = i, r.quiet+1
		if r.quiet >= 2 && waiting[i] >= 2 {
			r.until = now.Add(4 * time.Second)
			r.nextTry = now.Add(time.Second)
		} else if r.quiet >= 3 {
			delete(a.responses, key)
		}
	}
}

// Called only for new, unrestricted two-link elastic TCP allocations.
// Leave one natural retry every two seconds. Never open a probe socket.
func (a *adaptiveAllocation) replyAlternative(key uint64, chosen Adapter, now time.Time) (int, bool) {
	r := a.responses[key]
	if r == nil || !now.Before(r.until) || a.keys[r.silent].name != chosen.Name ||
		!a.elastic.usable(now) || now.Before(a.cooldownUntil) {
		return 0, false
	}
	if !now.Before(r.nextTry) {
		r.nextTry = now.Add(2 * time.Second)
		return 0, false
	}
	return 1 - r.silent, true
}
