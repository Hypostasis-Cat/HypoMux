package flow

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Socket I/O and per-path control/data I/O are independent. A blocked
// downstream Write must not interrupt heartbeats or traffic in reverse.
type eventKind byte

const (
	tcpRead eventKind = iota
	tcpWrite
	tcpFin
	arrived
	sent
	status
	failed
)

type event struct {
	kind  eventKind
	from  *link
	part  piece
	n     int
	state wire.State
	err   error
}

type workers struct {
	ctx    context.Context
	group  sync.WaitGroup
	events chan event
	reads  chan int
	writes chan []byte
}

func (w *workers) post(e event) bool {
	select {
	case w.events <- e:
		return true
	case <-w.ctx.Done():
		return false
	}
}

func (w *workers) tcp(socket *net.TCPConn, readLimit, writeLimit *Limit, budget *Budget) {
	w.group.Go(func() {
		var buf [wire.MaxData]byte
		for {
			select {
			case <-w.ctx.Done():
				return
			case size := <-w.reads:
				n, err := socket.Read(buf[:size])
				if n > 0 && !readLimit.Wait(w.ctx, n) {
					return
				}
				if n == 0 && err == nil {
					err = io.ErrNoProgress
				}
				// Right-size the retained block: many one-byte reads must never
				// reserve one MaxData backing array each.
				b := append([]byte(nil), buf[:n]...)
				if !w.post(event{kind: tcpRead, part: piece{data: b}, err: err}) || err != nil {
					return
				}
			}
		}
	})
	w.group.Go(func() {
		for {
			select {
			case <-w.ctx.Done():
				return
			case b := <-w.writes:
				if b == nil {
					w.post(event{kind: tcpFin, err: socket.CloseWrite()})
					return
				}
				if !budget.Take(uint64(len(b))) {
					w.post(event{kind: tcpWrite, err: ErrQuota})
					return
				}
				if !writeLimit.Wait(w.ctx, len(b)) {
					return
				}
				n, err := socket.Write(b)
				if !w.post(event{kind: tcpWrite, n: n, err: err}) || err != nil {
					return
				}
			}
		}
	})
}

type link struct {
	*carrier.Path
	estimate estimator
	health   pathHealth
	arrived  uint64
	// Only the coordinator changes these fields.
	busy                   bool
	suspect                bool // withheld from scheduling while a live peer can take over
	service                float64
	latest, echo, sequence uint64
	lastEcho               time.Time
	probeAt                time.Time
	probeSeq               uint64
	pace                   Limit
	data                   chan transmission
	control                chan wire.State
	cancel                 context.CancelFunc
}

func (l *link) stop() {
	l.cancel()
	l.Close()
}

func (l *link) update(s wire.State) {
	l.sequence++
	s.Sequence, s.Echo, s.Arrived = l.sequence, l.latest, l.arrived
	// Single producer, one-slot mailbox. Discard only an obsolete snapshot.
	select {
	case <-l.control:
	default:
	}
	l.control <- s
}

func (w *workers) path(p *carrier.Path, id uint64, rate int64) *link {
	ctx, cancel := context.WithCancel(w.ctx)
	l := &link{Path: p, lastEcho: time.Now(), pace: Limit{rate: rate},
		data: make(chan transmission, 1), control: make(chan wire.State, 1), cancel: cancel}
	spawn := func(run func() error) {
		w.group.Go(func() {
			if err := run(); err != nil && ctx.Err() == nil {
				w.post(event{kind: failed, from: l, err: err})
			}
		})
	}
	spawn(func() error {
		for {
			f, err := wire.Read(l.Control)
			if err != nil {
				return err
			}
			if f.Flow != id || f.Kind == wire.Reset {
				return wire.ErrProtocol
			}
			if l.TCP() && f.Kind == wire.Data {
				off, data, err := wire.DecodeData(f)
				if err != nil {
					return err
				}
				if !w.post(event{kind: arrived, from: l, part: piece{at: off, data: data, path: l.Index}}) {
					return nil
				}
				continue
			}
			s, err := wire.DecodeState(f)
			if err != nil {
				return err
			}
			if !w.post(event{kind: status, from: l, state: s}) {
				return nil
			}
		}
	})
	spawn(func() error {
		for {
			select {
			case <-ctx.Done():
				return nil
			case s := <-l.control:
				if err := s.Frame(id).Write(l.Control); err != nil {
					return err
				}
			}
		}
	})
	spawn(func() error {
		if l.TCP() {
			return nil // the shared TLS stream has a single reader above
		}
		for {
			off, b, err := wire.ReadData(l.Data, id)
			if err != nil {
				return err
			}
			if !w.post(event{kind: arrived, from: l, part: piece{at: off, data: b, path: l.Index}}) {
				return nil
			}
		}
	})
	spawn(func() error {
		scratch := make([]byte, wire.MaxData+wire.HeaderSize+8)
		for {
			select {
			case <-ctx.Done():
				return nil
			case b := <-l.data:
				if rate > 0 && !waitUntil(ctx, b.writeAt) {
					return nil
				}
				if err := wire.WriteData(l.Data, scratch, id, b.at, b.data); err != nil {
					return err
				}
				if !w.post(event{kind: sent, from: l, n: len(b.data)}) {
					return nil
				}
			}
		}
	})
	return l
}

// Limit paces the sum of payload across flows and NICs. Reservations are
// serialized; a slow consumer never holds the lock while sleeping.
// Keep at most one block (or 2 ms for sub-millisecond blocks) of clock
// drift, never carry idle time forward as a burst.
type Limit struct {
	mu   sync.Mutex
	next time.Time
	rate int64
}

// NewLimit takes kbit/s. A zero cap disables this additional limiter.
func NewLimit(kbps int64) *Limit {
	if kbps <= 0 {
		return nil
	}
	return &Limit{rate: kbps * 125}
}

// Wait paces n payload bytes and returns false on cancellation.
func (l *Limit) Wait(ctx context.Context, n int) bool {
	if l == nil {
		return true
	}
	return waitUntil(ctx, l.reserve(n))
}

func (l *Limit) reserve(n int) time.Time {
	if l.rate == 0 {
		return time.Now()
	}
	l.mu.Lock()
	now := time.Now()
	step := time.Duration(int64(n) * int64(time.Second) / l.rate)
	if now.Sub(l.next) > max(step, 2*time.Millisecond) {
		l.next = now
	}
	l.next = l.next.Add(step)
	until := l.next
	l.mu.Unlock()
	if until.Before(now) {
		return now
	}
	return until
}

func waitUntil(ctx context.Context, until time.Time) bool {
	d := time.Until(until)
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

var errPathsLost = errors.New("all authorized paths unavailable beyond grace period")
