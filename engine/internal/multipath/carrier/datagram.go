package carrier

import (
	"bytes"
	"context"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Each copy stays entirely on one path. A slow or closed QUIC connection
// must not stall another adapter or block the application reader.
type DatagramPaths struct {
	// Immutable for the lifetime of a ticket. All replacement generations
	// share the same sequence and completed-message window in mirror mode.
	BondingMode string
	sequence    uint32
	received    wire.DatagramWindow
	mu          sync.Mutex
	links       [wire.MaxPaths]*datagramLink
	next        int
	emptySince  time.Time
}

type datagramLink struct {
	path      *Path
	ctx       context.Context // lifetime of this authenticated generation
	heartbeat time.Time
	queue     chan datagram
	queued    int // includes any SendDatagram still blocked in QUIC
	control   udpControl
}

type datagram struct {
	address   netip.AddrPort
	data      []byte
	until     time.Time
	sequence  uint32
	submitted *atomic.Bool
}

// Only the current generation can refresh its own slot.
func (d *DatagramPaths) Alive(p *Path) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if l := d.links[p.Index]; l != nil && l.path == p {
		l.heartbeat = time.Now()
	}
}

func (l *datagramLink) stale(now time.Time) bool {
	return !l.heartbeat.IsZero() && now.Sub(l.heartbeat) > max(700*time.Millisecond, 3*l.control.rtt+250*time.Millisecond)
}

// Called under d.mu by a newly idle writer. Only unstarted, whole
// datagrams can change links. Taking ownership from the channel means
// that a slow writer can never submit another copy of the same message.
func (d *DatagramPaths) helpIdle(l *datagramLink, now time.Time) {
	if d.BondingMode == wire.ModeRedundant || d.BondingMode == wire.ModeFailover || l.stale(now) {
		return
	}
	if len(l.queue) != 0 || l.control.loss >= .03 || l.control.inflation() > 15*time.Millisecond ||
		d.links[l.path.Index] != l {
		return
	}
	for _, other := range d.links {
		if other == nil || other == l || len(other.queue) < 8 || other.control.blockedAt.IsZero() ||
			now.Sub(other.control.blockedAt) < 5*time.Millisecond {
			continue
		}
		select {
		case msg := <-other.queue:
			other.queued -= len(msg.data)
			l.queued += len(msg.data)
			l.control.reserve(now, len(msg.data)+48)
			l.queue <- msg
			return
		default:
		}
	}
}

func (d *DatagramPaths) Dispatch(address netip.AddrPort, data []byte) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	return d.dispatch(now, datagram{address: address, data: data})
}

// The lock covers path selection, sequence allocation and all enqueues.
// A rehomed message owns its buffer and preserves its original expiration.
func (d *DatagramPaths) dispatch(now time.Time, msg datagram) bool {
	var best *datagramLink
	var cost, age time.Duration
	n := len(msg.data)
	// Include the wire headers when comparing very small messages.
	size := n + 48*(1+max(0, n-1)/1024)
	var fresh bool
	for _, l := range d.links {
		if l != nil && !l.stale(now) && l.ctx.Err() == nil {
			fresh = true
			break
		}
	}
	var targets [wire.MaxPaths]*datagramLink
	for offset := range wire.MaxPaths {
		i := (d.next + offset) % wire.MaxPaths
		if d.BondingMode == wire.ModeFailover {
			i = offset
		}
		l := d.links[i]
		if l == nil || fresh && l.stale(now) || l.ctx.Err() != nil {
			continue
		}
		c := &l.control
		if now.Sub(c.sampled) >= 25*time.Millisecond {
			c.observe(now, l.path.Stats(), len(l.queue))
		}
		limit, ttl := c.limits(now)
		if len(l.queue) == cap(l.queue) || l.queued+n > limit {
			if d.BondingMode == wire.ModeFailover {
				break // overload alone must not use a standby link
			}
			continue
		}
		value := c.cost(now, l.queued, size)
		switch d.BondingMode {
		case wire.ModeLatency:
			value += c.rtt + c.duration(l.queued)
			ttl = min(ttl, 50*time.Millisecond)
		case wire.ModeSpeed:
			// Count queued service during slow start too. Avoid choosing
			// a saturated NIC just because its first few sends are cheap.
			value = max(value, c.duration(l.queued+size), c.finish.Sub(now))
		case wire.ModeRedundant:
			targets[i] = l
		case wire.ModeFailover:
			best, age = l, ttl
		}
		if d.BondingMode == wire.ModeFailover {
			break
		}
		// Treat nearly equal completion times as a tie, rotating by slot.
		if best == nil || value+250*time.Microsecond < cost {
			best, cost, age = l, value, ttl
		}
	}
	if best == nil {
		for _, l := range d.links {
			if l != nil {
				l.control.lastDrop = now
			}
		}
		return false
	}
	d.next = (best.path.Index + 1) % wire.MaxPaths
	if msg.until.IsZero() {
		msg.data = bytes.Clone(msg.data)
		msg.until = now.Add(age)
	}
	if d.BondingMode == wire.ModeRedundant {
		d.sequence++
		msg.sequence, msg.submitted = d.sequence, new(atomic.Bool)
	} else {
		targets[best.path.Index] = best
	}
	for _, l := range targets {
		if l == nil {
			continue
		}
		l.control.reserve(now, size)
		l.queued += n
		l.queue <- msg
	}
	return true
}

// Expired holds a ticket across short complete outages, even on a single
// adapter. The surrounding session owns the setup and inactivity deadlines.
func (d *DatagramPaths) Expired() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.expired()
}

func (d *DatagramPaths) expired() bool {
	return !d.emptySince.IsZero() && time.Since(d.emptySince) >= 8*time.Second
}

// Old peers discard this short frame before parsing an address. Capability
// belongs to this authenticated QUIC connection, never to a replacement.
const repairHello = "HMUDP-FE1"

type BondDatagrams struct {
	peer      atomic.Bool
	rx        wire.RepairReceiver
	mirror    *DatagramPaths
	fragments wire.DatagramReceiver
}

func (b *BondDatagrams) Receive(ctx context.Context, p *Path) (netip.AddrPort, []byte, error) {
	if addr, payload, ok := b.rx.Pending(); ok {
		return addr, payload, nil
	}
	for {
		f, err := p.Conn.ReceiveDatagram(ctx)
		if err != nil {
			return netip.AddrPort{}, nil, err
		}
		if d := b.mirror; d != nil {
			// Reassemble independently per path. A missing fragment on
			// one copy cannot block or invalidate another complete copy.
			addr, payload, ok := b.fragments.Accept(f)
			if ok {
				d.mu.Lock()
				l := d.links[p.Index]
				first := l != nil && l.path == p && d.received.First(f)
				d.mu.Unlock()
				if first {
					return addr, payload, nil
				}
			}
			continue
		}
		if string(f) == repairHello {
			b.peer.Store(true)
			continue
		}
		if addr, payload, ok := b.rx.Accept(f, time.Now()); ok {
			return addr, payload, nil
		}
	}
}

// Attach is the legacy single-path mode, without repair signaling.
func (d *DatagramPaths) Attach(p *Path, sent func(int)) (func(), bool) {
	return d.attach(p, nil, sent)
}

func (d *DatagramPaths) AttachBond(p *Path, bond *BondDatagrams, sent func(int)) (func(), bool) {
	return d.attach(p, bond, sent)
}

func (d *DatagramPaths) attach(p *Path, bond *BondDatagrams, sent func(int)) (func(), bool) {
	l := &datagramLink{path: p, ctx: p.Conn.Context(), queue: make(chan datagram, maxUDPQueue)}
	if bond != nil {
		l.heartbeat = time.Now()
		if d.BondingMode == wire.ModeRedundant {
			bond.mirror = d
		}
	}
	d.mu.Lock()
	old := d.links[p.Index]
	if d.expired() || old != nil && old.path.Generation >= p.Generation {
		d.mu.Unlock()
		return nil, false
	}
	d.links[p.Index] = l
	d.emptySince = time.Time{}
	d.mu.Unlock()
	if old != nil {
		old.path.Abort()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if bond != nil && bond.mirror == nil {
			if err := p.Conn.SendDatagram([]byte(repairHello)); err != nil {
				p.Abort()
				return
			}
		}
		var sender wire.DatagramSender
		var repair wire.RepairEncoder
		for {
			select {
			case <-p.Done():
				return
			case msg := <-l.queue:
				d.mu.Lock()
				now := time.Now()
				if d.links[p.Index] != l || l.ctx.Err() != nil {
					// Ownership moved out of the queue but not one fragment
					// entered the transport. Detach can only see the tail.
					d.handoff(now, msg)
					d.mu.Unlock()
					return
				}
				if now.After(msg.until) {
					l.queued -= len(msg.data)
					l.control.lastDrop = now
					d.mu.Unlock()
					continue
				}
				l.control.blockedAt = now
				protect := bond != nil && bond.peer.Load() && l.control.repair(now, len(l.queue))
				d.mu.Unlock()
				var parity []byte
				emit := func(frame []byte) error {
					if protect {
						parity = repair.Add(frame, now)
					}
					return p.Conn.SendDatagram(frame)
				}
				var err error
				if msg.submitted != nil {
					err = wire.SendDatagram(msg.sequence, msg.address, msg.data, emit)
				} else {
					err = sender.Send(msg.address, msg.data, emit)
				}
				d.mu.Lock()
				l.queued -= len(msg.data)
				l.control.blockedAt = time.Time{}
				if err == nil && time.Since(now) < 2*time.Millisecond {
					d.helpIdle(l, time.Now())
				}
				// A producer may have filled the queue while the worker was blocked.
				sendParity := parity != nil && time.Since(now) < 5*time.Millisecond && l.control.repair(time.Now(), len(l.queue))
				if sendParity {
					l.control.blockedAt = time.Now()
				}
				d.mu.Unlock()
				if err != nil {
					p.Abort()
					return
				}
				if msg.submitted == nil || msg.submitted.CompareAndSwap(false, true) {
					sent(len(msg.data))
				}
				if sendParity {
					// Repair is optional. An MTU error on the larger parity
					// packet must not take a working user path offline.
					err := p.Conn.SendDatagram(parity)
					d.mu.Lock()
					l.control.blockedAt = time.Time{}
					if err != nil {
						l.control.lastDrop = time.Now()
					}
					d.mu.Unlock()
				}
			}
		}
	}()
	return func() {
		d.mu.Lock()
		if d.links[p.Index] == l {
			d.links[p.Index] = nil
			if d.links == [wire.MaxPaths]*datagramLink{} {
				d.emptySince = time.Now()
			}
		}
		d.mu.Unlock()
		p.Close()
		<-done
		d.salvage(l)
	}, true
}

// No writer can consume this queue after detach. Move only complete,
// never-started messages. A partly submitted packet is never replayed.
func (d *DatagramPaths) salvage(l *datagramLink) {
	if d.BondingMode == wire.ModeRedundant {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for len(l.queue) != 0 {
		d.handoff(time.Now(), <-l.queue)
	}
}

func (d *DatagramPaths) handoff(now time.Time, msg datagram) {
	if msg.submitted == nil && now.Before(msg.until) {
		d.dispatch(now, msg)
	}
}
