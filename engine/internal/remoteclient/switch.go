package remoteclient

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

func pathMode(p *carrier.Path) string {
	if p.TCP() {
		return carrier.TCP
	}
	return carrier.QUIC
}

func alternate(mode string) string {
	if mode == carrier.TCP {
		return carrier.QUIC
	}
	return carrier.TCP
}

// On a cached choice or a failed path, give the preferred handshake a head
// start. A blocked transport must not consume the entire reconnect budget.
// No HELLO, JOIN or OPEN is sent until there is a single winner.
func (e Exit) raceDial(parent context.Context, index int, preferred string) (*carrier.Path, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	var wg sync.WaitGroup
	defer func() { cancel(); wg.Wait() }()
	results := make(chan sample)
	expedite := make(chan struct{})
	for _, mode := range []string{preferred, alternate(preferred)} {
		wg.Go(func() {
			if mode != preferred {
				select {
				case <-ctx.Done():
					return
				case <-time.After(200 * time.Millisecond):
				case <-expedite:
				}
			}
			p, err := dial(ctx, e.Sources[index], e.Node, e.Identity, mode, e.Wrap[index])
			select {
			case results <- sample{path: p, err: err}:
			case <-ctx.Done():
				if p != nil {
					p.Close()
				}
			}
		})
	}
	var first error
	for i := range 2 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-results:
			if r.err == nil {
				return r.path, nil
			}
			if i == 0 {
				first = r.err
				close(expedite)
			} else {
				return nil, errors.Join(first, r.err)
			}
		}
	}
	return nil, first
}

func (e Exit) remember(index int, p *carrier.Path) {
	if e.choices == nil {
		return
	}
	entry := &e.choices[index]
	entry.Lock()
	defer entry.Unlock()
	entry.mode, entry.until = pathMode(p), time.Now().Add(choiceTTL)
}

// One review per slot, shared by all short-lived flows on a loaded exit.
// Cooldown limits probe traffic and prevents mode oscillation.
func (e Exit) claimReview(index int, now time.Time) bool {
	if e.choices == nil {
		return true
	}
	entry := &e.choices[index]
	entry.Lock()
	defer entry.Unlock()
	if entry.measuring != nil || now.Before(entry.nextReview) {
		return false
	}
	entry.nextReview = now.Add(15 * time.Second)
	return true
}

// Keep forwarding on the active generation while authenticating and
// measuring the alternate. Only a convincing end-to-end improvement can
// move a live stream. A failed candidate never forces a healthy path down.
func (c *connection) watchAuto(ctx context.Context, index int, current *carrier.Path, generation uint32) (*carrier.Path, uint32) {
	var review time.Time
	for {
		select {
		case <-ctx.Done():
			return current, generation
		case <-current.Done():
			return current, generation
		case d := <-c.Options.Degraded[index]:
			now := time.Now()
			if d.Generation != current.Generation || generation >= 4096 || now.Before(review) || !c.claimReview(index, now) {
				continue
			}
			review = now.Add(15 * time.Second)
			test, stop := context.WithTimeout(ctx, 2*time.Second)
			candidate := measure(test, c.Sources[index], c.Node, c.Identity, alternate(pathMode(current)), c.probeTarget(), c.Wrap[index])
			stop()
			if candidate.err != nil {
				continue
			}
			p := candidate.path
			// The SYNC echo includes up to one heartbeat of scheduling jitter.
			// Compare against both a probe RTT and a full-size payload echo.
			cost := max(candidate.elapsed, time.Duration(candidate.info.RTTMS)*time.Millisecond)
			if cost*3/2+100*time.Millisecond >= d.Delay || ctx.Err() != nil {
				p.Close()
				continue
			}
			generation++
			if !c.joinReplacement(ctx, p, index, generation) {
				p.Close()
				continue
			}
			// flow.Run retires the prior path and reschedules its unacknowledged
			// ranges on attach. The target socket and ticket remain unchanged.
			current = p
			c.remember(index, p)
		}
	}
}

func (c *connection) joinReplacement(ctx context.Context, p *carrier.Path, index int, gen uint32) bool {
	setup, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	stop := context.AfterFunc(setup, p.Close)
	defer stop()
	if c.bind(setup, p, index, gen, false) != nil || c.open(p) != nil {
		return false
	}
	if (wire.Frame{Kind: wire.Ready, Flow: c.id}).Write(p.Control) != nil || p.Deadline(time.Time{}) != nil || !stop() {
		return false
	}
	select {
	case c.paths <- p:
		return true
	case <-ctx.Done():
		return false
	}
}
