package services

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

const (
	rangeIdle  = 5 * time.Second
	minRequest = 256 << 10
	minPrefix  = 64 << 10
)

// A plan lives for one verified download only. Rates describe this origin,
// including its per-request overhead, not the capacity of the adapter.
type rangePlan struct {
	job       *localTransfers
	clients   []*http.Client
	size      int64
	completed *atomic.Int64
	mu        sync.Mutex
	links     []rangeLink
	active    map[*rangeAttempt]struct{}
	balance   rangeBalance
}

type rangeLink struct {
	bps        float64
	sampled    time.Time
	avoidUntil time.Time
}

func (l rangeLink) rate(now time.Time) float64 {
	if now.Sub(l.sampled) > 30*time.Second || now.Before(l.avoidUntil) {
		return 0
	}
	return l.bps
}

type rangeAttempt struct {
	link, length, block   int
	started               time.Time
	cancel                context.CancelCauseFunc
	received, first, last atomic.Int64
}

func (a *rangeAttempt) advance(n int) {
	elapsed := int64(time.Since(a.started))
	if a.received.Load() == 0 {
		a.first.Store(elapsed)
	}
	a.last.Store(elapsed)
	a.received.Store(int64(n))
}

func newRangePlan(t *localTransfers, clients []*http.Client, size int64, completed *atomic.Int64) *rangePlan {
	return &rangePlan{job: t, clients: clients, size: size, completed: completed,
		links: make([]rangeLink, len(clients)), active: make(map[*rangeAttempt]struct{})}
}

// Only consider the explicitly selected interfaces. The transport performs
// the authoritative quota check again immediately before each request.
func (p *rangePlan) alternate(link int, now time.Time) int {
	best := -1
	for i, l := range p.links {
		if i == link || now.Before(l.avoidUntil) || (best >= 0 && l.rate(now) <= p.links[best].rate(now)) {
			continue
		}
		if m, ok := p.clients[i].Transport.(*meteredTransport); ok && m.record(0, true) != nil {
			continue
		}
		best = i
	}
	return best
}

// Target roughly one second on a proven slower link. Keep the checkpoint
// format fixed and avoid extra round trips on similar or fast links.
func (p *rangePlan) requestSize(link, remaining int, now time.Time) int {
	rate := p.links[link].rate(now)
	if rate == 0 || rate >= float64(remaining) {
		return remaining
	}
	for _, alt := range p.links {
		if alt.rate(now) >= 2*rate {
			n := minRequest
			for float64(n) < rate {
				n *= 2
			}
			if remaining-n >= minRequest {
				return n
			}
		}
	}
	return remaining
}

func (p *rangePlan) observe(link, n int, started time.Time) {
	if n < minPrefix {
		return
	}
	now := time.Now()
	speed := float64(n) / max(now.Sub(started).Seconds(), 0.001)
	l := &p.links[link]
	if old := l.rate(now); old > 0 {
		speed = (old + speed) / 2
	}
	l.bps, l.sampled = speed, now
}

var errRangeHandoff = errors.New("range handoff")

// No speculative duplicate GETs. A watchdog may stop one reader, but only
// its owner can select a replacement and request the remainder after Close.
func (p *rangePlan) watch(ctx context.Context) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			p.review(ctx, time.Now())
		}
	}
}

func (p *rangePlan) review(ctx context.Context, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	left := p.size - p.completed.Load()
	for a := range p.active {
		elapsed := now.Sub(a.started)
		n := a.received.Load()
		idle := elapsed - time.Duration(a.last.Load())
		streaming := elapsed - time.Duration(a.first.Load())
		// A late first byte alone says little about throughput. Move a
		// progressing tail only with a measured peer and a material ETA win.
		stalled := idle >= rangeIdle
		tail := left <= 8*int64(a.block) && n >= minPrefix && int64(a.length)-n >= minRequest &&
			streaming >= time.Second && idle < time.Second
		if n >= int64(a.length) || (!stalled && !tail) {
			continue
		}
		other := p.alternate(a.link, now)
		if other < 0 {
			continue
		}
		fast := p.links[other].rate(now)
		if stalled {
			// Don't swap two unproven links at the same instant. Re-evaluate
			// as soon as the peer finishes, even after the first idle window.
			if fast == 0 && left > int64(a.block) && idle < 2*rangeIdle {
				continue
			}
		} else {
			rate := float64(n) / streaming.Seconds()
			if !worthMoving(rate, fast, int64(a.length)-n) {
				continue
			}
		}
		p.job.mu.Lock()
		if ctx.Err() == nil && p.job.paused == nil && a.received.Load() == n {
			a.cancel(errRangeHandoff)
			delete(p.active, a)
		}
		p.job.mu.Unlock()
		if fast == 0 {
			// Let the first trial make progress before moving another
			// stalled request to an equally unproven interface.
			return
		}
	}
}

func worthMoving(rate, fast float64, remaining int64) bool {
	return rate > 0 && fast >= 3*rate && float64(remaining)*(1/rate-1/fast) >= 1.5
}

func (p *rangePlan) fetch(ctx context.Context, worker int, m transferMeta, start int64, block []byte) error {
	p.mu.Lock()
	now := time.Now()
	link := worker % len(p.clients)
	if now.Before(p.links[link].avoidUntil) {
		if alt := p.alternate(link, now); alt >= 0 {
			link = alt
		}
	} else if len(p.clients) == 2 && start >= rangeWorkers*downloadBlock && int64(len(block)) == downloadBlock {
		link = p.chooseWorkerLink(worker, (p.size-start-1)/downloadBlock+1, now)
	}
	p.mu.Unlock()

	for pos := 0; pos < len(block); {
		if err := p.job.wait(ctx); err != nil {
			return err
		}
		run, cancel := context.WithCancelCause(ctx)
		p.mu.Lock()
		begin := time.Now()
		size := p.requestSize(link, len(block)-pos, begin)
		a := &rangeAttempt{link: link, started: begin, length: size, block: len(block), cancel: cancel}
		p.active[a] = struct{}{}
		p.mu.Unlock()

		n, err := readBlock(run, p.clients[link], m, start+int64(pos), block[pos:pos+size], a)
		cancel(nil)
		handoff := errors.Is(context.Cause(run), errRangeHandoff) &&
			(errors.Is(err, errRangeHandoff) || errors.Is(err, context.Canceled))
		p.mu.Lock()
		delete(p.active, a)
		var invalid transferError
		if ctx.Err() != nil || errors.As(err, &invalid) {
			p.mu.Unlock()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if err == nil {
			pos += n
			p.observe(link, n, begin)
			if len(p.clients) == 2 && int64(n) == downloadBlock && pos == len(block) {
				p.balance.record(worker, link, begin, p.links[link].sampled)
			}
			if pos == len(block) {
				p.mu.Unlock()
				return nil
			}
		} else if handoff && n >= minPrefix && n < size {
			// Headers were verified before the first read. Only keep an
			// intentional cut, never an unsolicited short or corrupt reply.
			pos += n
			p.observe(link, n, begin)
		}
		now = time.Now()
		alt := p.alternate(link, now)
		if err == nil && (alt < 0 || p.size-p.completed.Load() > 8*int64(len(block)) ||
			!worthMoving(p.links[link].rate(now), p.links[alt].rate(now), int64(len(block)-pos))) {
			p.mu.Unlock()
			continue
		}
		if alt < 0 {
			p.mu.Unlock()
			return err
		}
		if err != nil && (!handoff || n < minPrefix) {
			p.links[link].avoidUntil = now.Add(5 * time.Second)
		}
		p.mu.Unlock()

		// One cross-link attempt at most per checkpoint, also after an
		// ordinary transport failure. Never retry a validator or disk error.
		if err := p.job.wait(ctx); err != nil {
			return err
		}
		p.job.update(func(s *TransferStatus) { s.Handoffs++ })
		begin = time.Now()
		n, err = readBlock(ctx, p.clients[alt], m, start+int64(pos), block[pos:], nil)
		if err == nil {
			p.mu.Lock()
			p.observe(alt, n, begin)
			p.mu.Unlock()
		}
		return err
	}
	return nil
}
