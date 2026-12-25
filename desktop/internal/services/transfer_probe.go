package services

import (
	"context"
	"net/http"
	"sync"
	"time"
)

const alternateProbeDelay = 750 * time.Millisecond

type transferProbe struct {
	meta           transferMeta
	first          int
	triedAlternate bool
	failed         int
	full           *http.Response
	stop           context.CancelFunc
}

func (p *transferProbe) close() {
	if p.full != nil {
		p.full.Body.Close()
	}
	if p.stop != nil {
		p.stop()
	}
}

// The fastest valid probe gets the first request, not a permanent weight.
// Never reuse a known failed probe for this download. A cancelled probe is
// not evidence that its link cannot carry a verified range.
func (p transferProbe) downloadClients(clients []*http.Client) []*http.Client {
	ordered := []*http.Client{clients[p.first]}
	for i, client := range clients {
		if i != p.first && i != p.failed {
			ordered = append(ordered, client)
		}
	}
	return ordered
}

// Only an explicitly repeatable direct download may send a second 0-0 GET.
// Both requests use the selected, metered clients. Join the loser before
// starting data transfers or flushing the quota book.
func (t *localTransfers) probeLinks(ctx context.Context, clients []*http.Client, address string, allow bool) (transferProbe, error) {
	p := transferProbe{failed: -1}
	if err := t.wait(ctx); err != nil {
		return p, err
	}
	if !allow || len(clients) < 2 {
		meta, err := p.request(ctx, clients[0], address)
		p.meta = meta
		return p, err
	}
	var wg sync.WaitGroup
	var attempts [2]transferProbe
	var problems [2]error
	results := make(chan int, 2)
	winner := -1
	defer func() {
		// Stop pending reads first. An already-open 200 response on the
		// winning connection must remain live for the entire download.
		for i := range attempts {
			if i != winner && attempts[i].stop != nil {
				attempts[i].stop()
			}
		}
		wg.Wait()
		for i := range attempts {
			if i != winner && attempts[i].full != nil {
				attempts[i].full.Body.Close()
			}
		}
	}()
	start := func(link int) {
		run, stop := context.WithCancel(ctx)
		a := &attempts[link]
		a.stop = stop
		wg.Go(func() {
			if err := t.wait(run); err != nil {
				return
			}
			a.meta, problems[link] = a.request(run, clients[link], address)
			results <- link
		})
	}
	start(0)
	timer := time.NewTimer(alternateProbeDelay)
	defer timer.Stop()
	var firstErr error
	for {
		select {
		case <-ctx.Done():
			return p, ctx.Err()
		case link := <-results:
			if ctx.Err() != nil {
				return p, ctx.Err()
			}
			if problems[link] == nil {
				winner = link
				a := attempts[link]
				a.first, a.failed, a.triedAlternate = link, p.failed, p.triedAlternate
				return a, nil
			}
			if firstErr != nil {
				return p, firstErr
			}
			firstErr, p.failed = problems[link], link
			if p.triedAlternate {
				continue
			}
		case <-timer.C:
			if p.triedAlternate {
				continue
			}
		}
		timer.Stop()
		p.triedAlternate = true
		start(1)
	}
}
