// Package observe publishes a single immutable network view to desktop,
// tray and automation. Readers never sample the engine themselves.
package observe

import (
	"context"
	"sync"
	"time"
)

type Point struct {
	sequence uint64             // publication that added this point, independent of wall time
	At       time.Time          `json:"at"`
	Download float64            `json:"download_bps"`
	Upload   float64            `json:"upload_bps"`
	Links    map[string]float64 `json:"links"`
	NIC      *NICRates          `json:"nic,omitempty"`
	TUN      *Rate              `json:"tun,omitempty"`
}

type View struct {
	AgentID  string         `json:"agent_id,omitempty"`
	Sequence uint64         `json:"sequence"`
	Snapshot EngineSnapshot `json:"snapshot"`
	// Zero also advertises incremental history support to a newly opened UI.
	HistoryKeep int     `json:"history_keep"`
	History     []Point `json:"history,omitempty"`
}

// HistoryAfter is for a reader holding a complete view of this same Agent.
// Only the suffix still present in the rolling window can be reused. A reset
// or a reader more than a window behind naturally gets the entire history.
func (v View) HistoryAfter(sequence uint64) View {
	if sequence == 0 || sequence > v.Sequence {
		return v
	}
	for n := len(v.History); n > 0; n-- {
		if v.History[n-1].sequence <= sequence {
			v.HistoryKeep = n
			v.History = v.History[n:]
			break
		}
	}
	return v
}

const HistorySize = 60

const (
	foregroundInterval = time.Second
	// The timeline treats gaps over 2.5s as missing observations. Keep
	// history continuous across UI restarts while halving background RPCs.
	backgroundTicks = 2
	// A subscription is a sequence of one-shot long polls. Bridge the short
	// gap between them without leaving a permanent registration on UI crash.
	observerLease = 2 * foregroundInterval
)

type Store struct {
	mu            sync.Mutex
	revision      uint64
	view          View
	changed       chan struct{}
	wake          chan struct{}
	observedUntil time.Time
}

func New(initial EngineSnapshot) *Store {
	return &Store{view: View{Sequence: 1, Snapshot: initial}, changed: make(chan struct{}), wake: make(chan struct{}, 1)}
}

func (s *Store) Read() View {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.view
}

// Changed lets an open tray follow publications without taking a foreground
// sampling lease. Obtain the signal before reading the current view.
func (s *Store) Changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

// DisplayChanged wakes readers without sampling, discarding an in-flight
// sample or inserting a synthetic point into the shared traffic history.
func (s *Store) DisplayChanged() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.signalLocked()
}

// Wait returns the most recent full snapshot. Slow observers can skip samples
// without maintaining a per-client queue or losing operation results.
func (s *Store) Wait(ctx context.Context, sequence uint64) View {
	s.mu.Lock()
	s.observedUntil = time.Now().Add(observerLease)
	if s.view.Sequence != sequence {
		v := s.view
		s.mu.Unlock()
		return v
	}
	changed := s.changed
	s.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-changed:
	}
	return s.Read()
}

func (s *Store) publishLocked(next EngineSnapshot) {
	prev := s.view.Snapshot
	if next.Phase == "stopped" || next.Phase == "starting" || !prev.StartedAt.Equal(next.StartedAt) || next.SessionBytes < prev.SessionBytes {
		s.view.History = nil
	}
	if !next.Stale && (next.Phase == "running" || next.Phase == "degraded") && !next.SampledAt.IsZero() &&
		(len(s.view.History) == 0 || next.SampledAt.After(s.view.History[len(s.view.History)-1].At)) {
		point := Point{
			sequence: s.view.Sequence + 1, At: next.SampledAt,
			Download: next.DownloadBPS, Upload: next.UploadBPS, NIC: next.NIC, TUN: next.TUN,
			Links: make(map[string]float64, len(next.Adapters)),
		}
		for _, link := range next.Adapters {
			point.Links[link.ID] = link.DownloadBPS
		}
		prior := s.view.History
		if len(prior) >= HistorySize {
			prior = prior[len(prior)-HistorySize+1:]
		}
		// Copy on publish because earlier snapshots may be in flight to a client.
		s.view.History = append(append(make([]Point, 0, len(prior)+1), prior...), point)
	}
	s.view.Snapshot = next
	s.signalLocked()
}

func (s *Store) signalLocked() {
	s.view.Sequence++
	close(s.changed)
	s.changed = make(chan struct{})
}

// Publish invalidates any sample that started before this lifecycle commit.
func (s *Store) Publish(next EngineSnapshot) {
	s.mu.Lock()
	s.revision++
	s.publishLocked(next)
	s.mu.Unlock()
}

// Publish committed choices without adding a traffic point or replacing a
// running session's mode. A pending sample may still contain the old strategy.
func (s *Store) UpdateScheduling(mode, strategy string, weighted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := &s.view.Snapshot
	if snap.Phase == "running" || snap.Phase == "degraded" {
		mode = snap.Mode
	}
	if snap.Mode == mode && snap.Strategy == strategy && snap.Weighted == weighted {
		return
	}
	s.revision++
	snap.Mode, snap.Strategy, snap.Weighted = mode, strategy, weighted
	s.signalLocked()
}

// A lifecycle transition changes the projected view immediately, even
// when the previous Core request is still waiting on IO. Do not invent
// a traffic sample for this notification.
func (s *Store) Refresh() {
	s.mu.Lock()
	s.revision++
	s.signalLocked()
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Store) sample(read func() (EngineSnapshot, error)) {
	s.mu.Lock()
	revision := s.revision
	s.mu.Unlock()
	snap, err := read()
	s.mu.Lock()
	defer s.mu.Unlock()
	if revision != s.revision {
		return
	}
	if err != nil {
		snap = s.view.Snapshot
		snap.Stale = true
		snap.Reason = err.Error()
	}
	s.publishLocked(snap)
}

func (s *Store) Run(ctx context.Context, read func() (EngineSnapshot, error)) {
	// Check demand on the fast clock. A new subscriber never triggers a
	// second producer or a burst of RPCs, even when many clients reattach.
	ticks := 0
	ticker := time.NewTicker(foregroundInterval)
	defer ticker.Stop()
	s.sample(read)
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case now := <-ticker.C:
			ticks++
			s.mu.Lock()
			observed := now.Before(s.observedUntil)
			s.mu.Unlock()
			if !observed && ticks < backgroundTicks {
				continue
			}
		}
		ticks = 0
		s.sample(read)
	}
}
