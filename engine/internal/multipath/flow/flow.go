package flow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

type Options struct {
	// Independent of per-slot carrier choice. Empty preserves Selection.
	BondingMode string `json:"bonding_mode,omitempty"`
	// Live is present only for monitored, desktop-managed exits.
	Live   *Monitor `json:"-"`
	tracks [wire.MaxPaths]*Track
	// Only an automatic client slot may request a comparison of carriers.
	Degraded [wire.MaxPaths]chan Degradation `json:"-"`
	// Independent sender settings, indexed by the immutable path slot.
	// Zero rate is unlimited. Zero weight is equivalent to 1.
	Rate      [wire.MaxPaths]int64
	Weight    [wire.MaxPaths]uint16
	Selection Selection
	// Shared across all sessions when the operator sets a node budget.
	ReadLimit, WriteLimit *Limit
	Budget                *Budget
	Chunk                 int
	Grace                 time.Duration
	PathTimeout           time.Duration
	// IdleTimeout counts time without delivered payload in either direction.
	// Zero retains the lab's external lifetime limit.
	IdleTimeout time.Duration
}

func (o Options) Validate() error { return o.defaults() }

func (o *Options) defaults() error {
	if _, ok := wire.BondingCode(o.BondingMode); !ok {
		return errors.New("invalid bonding mode")
	}
	if o.Selection == "" {
		o.Selection = Balanced
	}
	if o.Selection != Balanced && o.Selection != Earliest && o.Selection != Adaptive {
		return errors.New("unknown path scheduler")
	}
	if o.Chunk == 0 {
		o.Chunk = 16 << 10
	}
	if o.Grace == 0 {
		o.Grace = 8 * time.Second
	}
	if o.PathTimeout == 0 {
		o.PathTimeout = 900 * time.Millisecond
	}
	if o.Chunk < 1 || o.Chunk > wire.MaxData || o.Grace < 0 || o.PathTimeout < 3*heartbeat || o.IdleTimeout < 0 {
		return errors.New("invalid flow limits")
	}
	switch o.BondingMode {
	case wire.ModeSpeed, wire.ModeFailover, wire.ModeRedundant, wire.ModeLatency:
		// User policy is explicit. Never let a solo calibration override it.
		o.Selection = Earliest
		if o.BondingMode == wire.ModeLatency {
			o.Chunk = min(o.Chunk, 4096)
		}
	}
	for i := range o.Weight {
		if o.Rate[i] < 0 {
			return errors.New("negative path rate")
		}
		if o.Weight[i] == 0 {
			o.Weight[i] = 1
		}
	}
	return nil
}

type PathStats struct {
	Generation   uint32 `json:"generation"`
	Assigned     uint64 `json:"assigned"`
	Delivered    uint64 `json:"delivered"`
	Received     uint64 `json:"received"`
	Repaired     uint64 `json:"repair_sent"`
	PeerRepaired uint64 `json:"repair_received"`
	Drops        int    `json:"drops"`
	RTTMicros    int64  `json:"rtt_us"`
	QUICSent     uint64 `json:"quic_sent"`
	QUICReceived uint64 `json:"quic_received"`
	LostPackets  uint64 `json:"quic_lost_packets"`
}

type Stats struct {
	ID          string         `json:"flow"`
	Sent        uint64         `json:"committed_out"`
	Received    uint64         `json:"committed_in"`
	SendPeak    uint64         `json:"retained_peak"`
	ReceivePeak uint64         `json:"reorder_peak"`
	Duplicate   uint64         `json:"duplicate_in"`
	Paths       []PathStats    `json:"paths"`
	Adaptive    *AdaptiveStats `json:"adaptive,omitempty"`
}

const heartbeat = 100 * time.Millisecond

type bridge struct {
	opts   Options
	id     uint64
	server bool
	tx     send
	rx     receive
	workers
	reading, writing, dirty, peerDone bool
	paths                             [wire.MaxPaths]*link
	stats                             Stats
	lastSync                          time.Time
	lastCommit                        uint64
	offline                           time.Time
	adapt                             adaptation
}

// Run owns socket until completion. The caller owns the attachment channel
// and cancels handshakes when Run returns. Each path is a new generation of
// one permitted source. It never creates or redials the destination socket.
func Run(parent context.Context, socket *net.TCPConn, id uint64, server bool, count int, paths <-chan *carrier.Path, opts Options) (Stats, error) {
	defer socket.Close()
	if id == 0 || count < 1 || count > wire.MaxPaths {
		return Stats{}, wire.ErrProtocol
	}
	if err := opts.defaults(); err != nil {
		return Stats{}, err
	}
	ctx, cancel := context.WithCancel(parent)
	b := &bridge{id: id, opts: opts, server: server, offline: time.Now(),
		stats:   Stats{ID: fmt.Sprintf("%016x", id), Paths: make([]PathStats, count)},
		workers: workers{ctx: ctx, events: make(chan event, 32), reads: make(chan int, 1), writes: make(chan []byte, 1)}}
	b.tcp(socket, opts.ReadLimit, opts.WriteLimit, opts.Budget)
	err := b.run(paths)
	if opts.Selection == Adaptive {
		result := b.adapt.result
		b.stats.Adaptive = &result
	}
	cancel()
	if err != nil {
		// Do not present a truncated stream to the caller as a clean EOF.
		_ = socket.SetLinger(0)
	}
	_ = socket.Close()
	for _, l := range b.paths {
		if l != nil {
			if err != nil {
				if l.TCP() {
					// TLS has no QUIC application error. Send RESET before
					// closing so quota/protocol failures do not cause retries.
					_ = l.Deadline(time.Now().Add(75 * time.Millisecond))
					_ = (wire.Frame{Kind: wire.Reset, Flow: id}).Write(l.Control)
				}
				l.Abort()
			}
			b.detach(l, false)
		}
	}
	b.group.Wait()
	b.stats.Sent, b.stats.Received = b.tx.acked, b.rx.committed
	b.stats.SendPeak, b.stats.ReceivePeak, b.stats.Duplicate = b.tx.peak, b.rx.peak, b.rx.duplicates
	for i := range b.stats.Paths {
		b.stats.Paths[i].Delivered = b.tx.peer[i]
		b.stats.Paths[i].Received = b.rx.delivered[i]
	}
	return b.stats, err
}

func (b *bridge) done() bool { return b.tx.closed && b.rx.closed }

var ErrIdle = errors.New("no payload delivery before idle timeout")

func (b *bridge) run(incoming <-chan *carrier.Path) error {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	lastDelivery := time.Now()
	var sent, received uint64
	for {
		select {
		case <-b.ctx.Done():
			return b.ctx.Err()
		case p, ok := <-incoming:
			if !ok {
				incoming = nil
				continue
			}
			if err := b.attach(p); err != nil {
				p.Close()
				return err
			}
		case ev := <-b.events:
			if err := b.handle(ev); err != nil {
				return err
			}
		case now := <-tick.C:
			// Neither heartbeat frames nor retransmissions keep a session alive.
			if b.opts.IdleTimeout > 0 {
				if sent != b.tx.acked || received != b.rx.committed {
					sent, received, lastDelivery = b.tx.acked, b.rx.committed, now
				} else if now.Sub(lastDelivery) >= b.opts.IdleTimeout {
					return ErrIdle
				}
			}
			for _, l := range b.paths {
				if l != nil && now.Sub(l.lastEcho) > b.opts.PathTimeout {
					b.detach(l, true)
				}
			}
			b.reviewLiveness(now)
			if b.dirty || now.Sub(b.lastSync) >= heartbeat {
				b.sync()
			}
			if b.opts.Selection == Adaptive && !b.tx.fin {
				b.observePaths(now)
			}
		}
		if b.done() && ((!b.server && b.peerDone) || (b.server && b.active() == 0)) {
			return nil
		}
		if b.active() == 0 {
			if b.offline.IsZero() {
				b.offline = time.Now()
			}
			if time.Since(b.offline) >= b.opts.Grace {
				return errPathsLost
			}
		} else {
			b.offline = time.Time{}
		}
		// Commit only after an actual TCP write. Both directions can continue
		// independently while the opposite direction is back-pressured.
		if !b.writing && !b.rx.closed {
			if data := b.rx.available(); len(data) != 0 || b.rx.fin && b.rx.committed == b.rx.final {
				b.writing = true
				b.writes <- data
			}
		}
		b.schedule()
		if !b.reading && b.active() > 0 && b.tx.credit(b.opts.Chunk) && b.tx.pending() == nil {
			b.reading = true
			b.reads <- b.opts.Chunk
		}
	}
}

func (b *bridge) active() int {
	n := 0
	for _, l := range b.paths {
		if l != nil {
			n++
		}
	}
	return n
}

func (b *bridge) attach(p *carrier.Path) error {
	if p.Index < 0 || p.Index >= len(b.stats.Paths) || p.Generation == 0 {
		return wire.ErrProtocol
	}
	s := &b.stats.Paths[p.Index]
	if p.Generation <= s.Generation {
		p.Close()
		return nil
	}
	if old := b.paths[p.Index]; old != nil {
		b.detach(old, true)
	}
	l := b.path(p, b.id, b.opts.Rate[p.Index])
	l.estimate.start(p.Stats().MinRTT, b.opts.Rate[p.Index])
	for _, other := range b.paths {
		if other != nil {
			l.service = max(l.service, other.service)
		}
	}
	b.paths[p.Index] = l
	if track := b.opts.tracks[p.Index]; track != nil {
		track.Up()
		track.RTT(p.Stats().SmoothedRTT)
	}
	s.Generation = p.Generation
	if b.opts.Selection == Adaptive {
		b.observePaths(time.Now())
	}
	b.sync()
	return nil
}

func (b *bridge) detach(l *link, failed bool) {
	s := &b.stats.Paths[l.Index]
	q := l.Stats()
	s.RTTMicros = q.SmoothedRTT.Microseconds()
	s.QUICSent += q.BytesSent
	s.QUICReceived += q.BytesReceived
	s.LostPackets += q.PacketsLost
	if failed && !b.done() {
		s.Drops++
		b.opts.tracks[l.Index].Down()
	}
	b.paths[l.Index] = nil
	b.tx.lost(l.Index)
	if failed && b.opts.Selection == Adaptive && !b.done() {
		b.observePaths(time.Now())
	}
	l.stop()
}

func (b *bridge) sync() {
	s := wire.State{Committed: b.rx.committed, GapEnd: b.rx.gap(), Delivered: b.rx.delivered}
	for i, p := range b.stats.Paths {
		s.Repaired[i] = p.Repaired
	}
	if b.tx.fin {
		s.Flags |= wire.Fin
		s.Final = b.tx.next
	}
	if b.rx.closed {
		s.Flags |= wire.FinAck
	}
	if b.done() {
		s.Flags |= wire.Complete
	}
	for _, l := range b.paths {
		if l != nil {
			l.update(s)
			if (b.opts.Degraded[l.Index] != nil || l.TCP() && b.opts.Live != nil) && l.probeSeq == 0 && time.Since(l.probeAt) >= heartbeat {
				l.probeAt, l.probeSeq = time.Now(), l.sequence
			}
		}
	}
	b.lastSync, b.lastCommit, b.dirty = time.Now(), s.Committed, false
}

func (b *bridge) handle(e event) error {
	l := e.from
	if l != nil && b.paths[l.Index] != l {
		return nil
	} // late events of a retired generation
	switch e.kind {
	case tcpRead:
		b.reading = false
		if len(e.part.data) > 0 {
			if !b.opts.Budget.Take(uint64(len(e.part.data))) {
				return ErrQuota
			}
			if err := b.tx.append(e.part.data); err != nil {
				return err
			}
		}
		if errors.Is(e.err, io.EOF) {
			b.tx.fin = true
			b.sync()
			return nil
		}
		return e.err
	case tcpWrite:
		b.writing = false
		if e.n > 0 {
			before := b.rx.delivered
			if err := b.rx.commit(e.n); err != nil {
				return err
			}
			if b.opts.Live != nil {
				for i, v := range b.rx.delivered {
					b.opts.tracks[i].Add(0, v-before[i])
				}
			}
			b.dirty = true
			if b.rx.committed-b.lastCommit >= 64<<10 {
				b.sync()
			}
		} else if e.err == nil {
			return io.ErrShortWrite
		}
		return e.err
	case tcpFin:
		if e.err != nil {
			return e.err
		}
		b.rx.closed, b.writing = true, false
		b.sync()
	case arrived:
		if err := b.rx.add(e.part); err != nil {
			return err
		}
		l.arrived += uint64(len(e.part.data))
		// TLS serializes DATA and SYNC. A slow but advancing TCP queue
		// can delay a heartbeat past the timeout. Count actual progress
		// on this path, never a stale ACK or another path's delivery.
		if l.TCP() {
			l.lastEcho = time.Now()
		}
		b.dirty = true
	case sent:
		l.busy = false
	case failed:
		if errors.Is(e.err, wire.ErrProtocol) || carrier.IsReset(e.err) {
			return e.err
		}
		b.detach(l, true)
	case status:
		s := e.state
		if s.Sequence <= l.latest || s.Echo > l.sequence || s.Echo < l.echo {
			return wire.ErrProtocol
		}
		l.latest = s.Sequence
		q := l.Stats()
		track := b.opts.tracks[l.Index]
		if !l.TCP() {
			track.RTT(q.SmoothedRTT)
		}
		if l.probeSeq != 0 && s.Echo >= l.probeSeq {
			// A real SYNC echo includes queueing and one peer heartbeat.
			now := time.Now()
			elapsed := now.Sub(l.probeAt)
			l.probeSeq = 0
			if l.TCP() {
				track.RTT(elapsed)
			}
			if ch := b.opts.Degraded[l.Index]; ch != nil && !b.done() &&
				l.health.sustained(now, elapsed, q.MinRTT, l.arrived+s.Arrived) {
				select {
				case ch <- Degradation{Generation: l.Generation, Delay: elapsed}:
				default:
				}
			}
		}
		tcpProgress := l.TCP() && s.Arrived > l.estimate.arrived
		if err := l.estimate.feedback(time.Now(), s.Arrived, q.MinRTT, q.MeanDeviation); err != nil {
			return err
		}
		if s.Echo > l.echo || tcpProgress {
			l.echo = s.Echo
			l.lastEcho = time.Now()
		}
		for i := range s.Delivered {
			if i >= len(b.stats.Paths) && (s.Delivered[i] != 0 || s.Repaired[i] != 0) {
				return wire.ErrProtocol
			}
			if i < len(b.stats.Paths) {
				p := &b.stats.Paths[i]
				if s.Delivered[i] > p.Assigned {
					return wire.ErrProtocol
				}
				p.PeerRepaired = max(p.PeerRepaired, s.Repaired[i])
			}
		}
		if s.Flags&wire.Fin != 0 {
			if err := b.rx.finish(s.Final); err != nil {
				return err
			}
		}
		before := b.tx.closed
		delivered := b.tx.peer
		if err := b.tx.ack(s); err != nil {
			return err
		}
		if b.opts.Live != nil {
			for i, v := range b.tx.peer {
				b.opts.tracks[i].Add(v-delivered[i], 0)
			}
		}
		if s.Flags&wire.Complete != 0 {
			b.peerDone = true
		}
		if !before && b.tx.closed {
			b.sync()
		}
	}
	return nil
}

// Prefer the least served available path (weighted byte fairness). With
// paced or slow writers, a busy path has no queue for additional data.
// A healthy fast path therefore never waits behind a stopped slow writer.
func (b *bridge) choose(except int, repair bool) *link {
	var best *link
	var bestDelay time.Duration
	var mask uint8
	if b.opts.Selection == Adaptive && !repair {
		mask = b.adapt.mask
	}
	for _, l := range b.paths {
		if l == nil || l.suspect || l.Index == except || mask != 0 && mask&(1<<l.Index) == 0 {
			continue
		}
		// A busy primary is not a failure. Pace behind it until it loses
		// health, keeping standby paths ready for repairs and failover.
		if b.opts.BondingMode == wire.ModeFailover && !repair {
			if _, full := l.estimate.cost(b.opts.Chunk); l.busy || full {
				return nil
			}
			return l
		}
		if l.busy {
			continue
		}
		if b.opts.Selection != Balanced {
			var delay time.Duration
			var full bool
			if b.opts.BondingMode == wire.ModeLatency && !repair {
				delay, full = l.estimate.latencyCost(b.opts.Chunk)
			} else if (b.opts.Selection == Adaptive || b.opts.BondingMode == wire.ModeSpeed) && !repair {
				delay, full = l.estimate.adaptiveCost(b.opts.Chunk)
			} else {
				delay, full = l.estimate.cost(b.opts.Chunk)
			}
			if full && except < 0 {
				continue
			}
			// Give each path a fair share during the combined measurement,
			// even if a capped source could fit on the lowest RTT path.
			if mask != 0 && mask == b.adapt.live {
				if best == nil || l.service-b.adapt.jointStart[l.Index] < best.service-b.adapt.jointStart[best.Index] {
					best = l
				}
				continue
			}
			if best == nil || delay < bestDelay || (delay == bestDelay && l.service < best.service) {
				best, bestDelay = l, delay
			}
		} else if best == nil || l.service < best.service {
			best = l
		}
	}
	return best
}

func (b *bridge) dispatch(h *segment, l *link) {
	size := uint64(len(h.data))
	if h.attempts > 0 {
		b.stats.Paths[l.Index].Repaired += size
	}
	h.path, h.writeAt = l.Index, b.submit(h.piece, l, h.attempts == 0)
	h.attempts++
	b.tx.dispatched = max(b.tx.dispatched, h.end())
	if b.opts.BondingMode != wire.ModeRedundant || h.attempts != 1 {
		return
	}
	// Share the immutable payload. A slow copy may never hold up the first
	// writer or consume extra logical window credit or application quota.
	for _, other := range b.paths {
		if other == nil || other == l || other.busy || other.suspect {
			continue
		}
		if _, full := other.estimate.cost(len(h.data)); full {
			continue
		}
		b.submit(h.piece, other, true)
		h.mirrors |= 1 << other.Index
	}
}

func (b *bridge) submit(part piece, l *link, fresh bool) time.Time {
	size := uint64(len(part.data))
	b.stats.Paths[l.Index].Assigned += size
	// A paced block cannot yet have been lost. Start its gap timer when
	// eligible to write, even if the QUIC write itself subsequently stalls.
	at := l.pace.reserve(len(part.data))
	part.path = l.Index
	l.estimate.assign(size, at, fresh && (b.opts.Selection == Adaptive || b.opts.BondingMode == wire.ModeSpeed))
	l.service += float64(size) / float64(b.opts.Weight[l.Index])
	l.busy = true
	l.data <- transmission{piece: part, writeAt: at}
	return at
}

func (b *bridge) schedule() {
	// A later range really has arrived. Allow one speculative duplicate
	// for just the oldest hole, never for a slow or zero-window TCP writer.
	if b.tx.hole && len(b.tx.queue) > 0 {
		h := b.tx.queue[0]
		wait := 300 * time.Millisecond
		if b.opts.BondingMode == wire.ModeLatency {
			wait = 90 * time.Millisecond
		}
		if h.path >= 0 && b.opts.Selection != Balanced {
			e := b.paths[h.path].estimate
			wait = max(wait, 2*e.rtt+4*e.deviation+50*time.Millisecond)
		}
		if h.path >= 0 && h.mirrors == 0 && !h.extra && time.Since(h.writeAt) > wait {
			if l := b.choose(h.path, true); l != nil {
				h.extra = true
				b.dispatch(h, l)
			}
		}
	}
	for {
		h := b.tx.pending()
		if h == nil {
			return
		}
		l := b.choose(-1, h.attempts > 0)
		if l == nil {
			return
		}
		b.dispatch(h, l)
	}
}
