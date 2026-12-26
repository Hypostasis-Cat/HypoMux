package services

import "time"

// A two-link download starts with four workers on each interface. Lend
// one worker at a time, only when it needs a new checkpoint. Keep one
// worker on the slower path to notice recovery during sustained transfers.
// All state belongs to this download and is protected by rangePlan.mu.
type rangeBalance struct {
	recent    [2][2]blockSample
	borrowers [rangeWorkers/2 - 1]int
	count     int
	trial     rangeTrial
	retryAt   [2]time.Time
	confirmed blockSample
}

type blockSample struct {
	at   time.Time
	rate float64
}

type rangeTrial struct {
	started time.Time
	link    int
	before  float64
	elapsed time.Duration
	samples int
	seen    [rangeWorkers]bool
}

// Only complete, first-attempt blocks are comparable. In particular, short
// suffixes, saved blocks and periods of stalled reads cannot earn a worker.
func (b *rangeBalance) record(worker, link int, started, end time.Time) {
	elapsed := max(end.Sub(started), time.Millisecond)
	recent := &b.recent[link]
	recent[1], recent[0] = recent[0], blockSample{end, float64(downloadBlock) / elapsed.Seconds()}
	trial := &b.trial
	if trial.started.IsZero() || link != trial.link || started.Before(trial.started) || trial.seen[worker] {
		return
	}
	// A single fast worker finishing repeatedly cannot stand in for
	// the newly assigned one, or hide another worker losing throughput.
	trial.seen[worker] = true
	trial.elapsed += elapsed
	trial.samples++
	parallel := rangeWorkers/2 + b.count
	if trial.samples < parallel {
		return
	}
	// Estimate the receiver's aggregate gain at the new concurrency.
	// It must pay for the displaced worker and leave a margin for noise.
	after := float64(parallel) * float64(trial.samples) * float64(downloadBlock) / trial.elapsed.Seconds()
	if after < 1.03*trial.before {
		b.count--
		b.retryAt[link] = end.Add(30 * time.Second)
	} else {
		b.confirmed = blockSample{end, after / float64(parallel)}
	}
	b.trial = rangeTrial{}
}

func (p *rangePlan) chooseWorkerLink(worker int, pending int64, now time.Time) int {
	b := &p.balance
	home := worker % 2
	fast := 0
	if b.recent[1][0].rate > b.recent[0][0].rate {
		fast = 1
	}
	slow := 1 - fast
	// The last few blocks may run out before a second slow worker
	// finishes. Only use a single slower sample for a short, clear tail.
	shortTail := pending <= rangeWorkers && b.recent[slow][1].at.IsZero()
	for i, samples := range b.recent {
		oldest := samples[1].at
		if shortTail && i == slow {
			oldest = samples[0].at
		}
		if oldest.IsZero() || now.Sub(oldest) > 5*time.Second || oldest.Before(p.links[i].avoidUntil) {
			b.count, b.trial = 0, rangeTrial{}
			return home
		}
	}
	high := min(b.recent[fast][0].rate, b.recent[fast][1].rate)
	low := max(b.recent[slow][0].rate, b.recent[slow][1].rate)
	if high < 2*low || b.count > 0 && b.borrowers[0]%2 != slow {
		b.count, b.trial = 0, rangeTrial{}
		return home
	}
	if home == fast || p.alternate(home, now, downloadBlock) != fast {
		return home
	}
	for _, id := range b.borrowers[:b.count] {
		if id == worker {
			return fast
		}
	}
	if high < 3*low || shortTail && high < 4*low {
		return home
	}
	// Only count workers that have demonstrated an aggregate gain. The
	// current trial may still be saturating the receiving interface.
	parallel := int64(rangeWorkers/2 + b.count)
	if !b.trial.started.IsZero() {
		parallel--
	}
	if pending <= 2*rangeWorkers && high*float64(parallel) > 1.15*low*float64(pending+parallel) {
		return fast
	}
	if pending <= rangeWorkers {
		return home
	}
	if b.count == len(b.borrowers) || !b.trial.started.IsZero() || now.Before(b.retryAt[fast]) {
		return home
	}
	// Moving the penultimate worker needs fresh evidence from both paths
	// after the six-worker trial. A stale slow sample cannot justify 7+1.
	if b.count == 2 && (high < 4*low || high < .9*b.confirmed.rate || !b.recent[slow][0].at.After(b.confirmed.at)) {
		return home
	}
	before := float64(rangeWorkers/2+b.count)*max(b.recent[fast][0].rate, b.recent[fast][1].rate) + low
	b.trial = rangeTrial{started: now, link: fast, before: before}
	b.borrowers[b.count] = worker
	b.count++
	return fast
}
