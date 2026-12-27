package flow

import (
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Monitor belongs to one exit. A slot is an immutable interface selection,
// shared by all connections using it. Sampling never probes the network.
type Monitor struct {
	slots [wire.MaxPaths]slot
}

type slot struct {
	mu          sync.Mutex
	up, down    uint64
	last        time.Time
	lastFailure time.Time
	tracks      map[*Track]struct{}
}

// Track spans the lifetime of a single application flow on one interface,
// including reconnects. All methods accept nil for unmonitored connections.
type Track struct {
	slot                           *slot
	udp, connected, failed, closed bool
	rtt                            time.Duration
}

func (m *Monitor) track(index int, udp bool) *Track {
	if m == nil || index < 0 || index >= len(m.slots) {
		return nil
	}
	s := &m.slots[index]
	t := &Track{slot: s, udp: udp}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tracks == nil {
		s.tracks = make(map[*Track]struct{})
	}
	s.tracks[t] = struct{}{}
	return t
}

func (m *Monitor) UDP(index int) *Track { return m.track(index, true) }

// BeginTCP is called on the per-connection copy of Options before dialing.
func (o *Options) BeginTCP(count int) func() {
	if o.Live == nil {
		return func() {}
	}
	for i := range count {
		o.tracks[i] = o.Live.track(i, false)
	}
	return func() {
		for _, t := range o.tracks {
			t.Close()
		}
	}
}

func (o *Options) FailedTCP(index int) { o.tracks[index].Down() }

func (t *Track) Up() {
	if t == nil {
		return
	}
	s := t.slot
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.closed {
		return
	}
	t.connected, t.failed = true, false
	s.lastFailure = time.Time{}
}

func (t *Track) Down() {
	if t == nil {
		return
	}
	s := t.slot
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.closed {
		return
	}
	t.connected, t.failed, t.rtt = false, true, 0
	s.lastFailure = time.Now()
}

func (t *Track) Close() {
	if t == nil {
		return
	}
	s := t.slot
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tracks, t)
	t.closed = true
}

func (t *Track) RTT(rtt time.Duration) {
	if t == nil || rtt <= 0 || rtt > time.Minute {
		return
	}
	s := t.slot
	s.mu.Lock()
	t.rtt = rtt
	s.mu.Unlock()
}

// Add is a delta of delivered TCP bytes or successfully submitted/received
// UDP payload. Late ACKs still count for the path that first delivered them.
func (t *Track) Add(sent, received uint64) {
	if t == nil || (sent == 0 && received == 0) {
		return
	}
	s := t.slot
	s.mu.Lock()
	if !t.closed {
		s.up += sent
		s.down += received
	}
	s.mu.Unlock()
}

type PathSample struct {
	IfIndex int     `json:"if_index"`
	State   string  `json:"state"`
	UpBPS   uint64  `json:"up_bps"`
	DownBPS uint64  `json:"down_bps"`
	RTTMS   float64 `json:"rtt_ms"`
	TCP     int     `json:"tcp"`
	UDP     int     `json:"udp"`
}

// Sample once on startup and once per second thereafter. Counters remain
// on the slot after a short connection closes between two samples.
func (m *Monitor) Sample(index, ifIndex int, at time.Time) PathSample {
	s := &m.slots[index]
	s.mu.Lock()
	defer s.mu.Unlock()
	p := PathSample{IfIndex: ifIndex, State: "idle"}
	if !s.last.IsZero() && at.After(s.last) {
		dt := at.Sub(s.last).Seconds()
		p.UpBPS = uint64(float64(s.up) * 8 / dt)
		p.DownBPS = uint64(float64(s.down) * 8 / dt)
		s.up, s.down = 0, 0
	}
	s.last = at
	fail := !s.lastFailure.IsZero() && at.Sub(s.lastFailure) < 4*time.Second
	var sum time.Duration
	var n int
	for t := range s.tracks {
		fail = fail || t.failed
		if !t.connected {
			continue
		}
		if t.udp {
			p.UDP++
		} else {
			p.TCP++
		}
		if t.rtt > 0 {
			sum += t.rtt
			n++
		}
	}
	if n > 0 {
		p.RTTMS = float64(sum) / float64(time.Millisecond) / float64(n)
	}
	switch {
	case p.TCP+p.UDP > 0:
		if fail {
			p.State = "degraded"
		} else {
			p.State = "active"
		}
	case fail:
		p.State = "offline"
	case len(s.tracks) > 0:
		p.State = "connecting"
	}
	return p
}
