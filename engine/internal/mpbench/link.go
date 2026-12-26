package mpbench

import (
	"bytes"
	"context"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
)

const (
	Upstream uint32 = 1 << iota
	Downstream
)

// Impairments are per-path datagram counts at the client socket. They
// distinguish injected loss from an overloaded emulation queue.
type Impairments struct {
	CutUp   uint64 `json:"cut_up"`
	CutDown uint64 `json:"cut_down"`
	Random  uint64 `json:"random"`
	Queue   uint64 `json:"queue"`
	Slowed  uint64 `json:"throttled"`
}

// Link shapes the actual QUIC datagrams, not the application's clock or
// the goodput calculation. The wire budget includes ACK and repair traffic.
// Use a separate Link per path. Outage survives a QUIC reconnection.
type Link struct {
	UpKbps, DownKbps                      int64
	SharedDown                            *SharedLink
	RTT                                   time.Duration
	Jitter                                time.Duration
	LossPPM                               int
	Seed                                  uint64
	Outage                                atomic.Uint32
	ThrottleKbps                          atomic.Int64
	Drops                                 atomic.Uint64
	cutUp, cutDown, random, queue, slowed atomic.Uint64
}

// SharedLink serializes datagrams from multiple sockets behind a single
// emulated downlink. It is deliberately invisible to both flow schedulers.
type SharedLink struct {
	Kbps int64
	mu   sync.Mutex
	next time.Time
}

func (s *SharedLink) reserve(at time.Time, n int) (time.Time, bool) {
	if s == nil || s.Kbps <= 0 {
		return at, true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.next.Sub(at) > 180*time.Millisecond {
		return at, false
	}
	if s.next.Before(at) {
		s.next = at
	}
	s.next = s.next.Add(time.Duration(int64(n) * 8 * 1e6 / s.Kbps))
	return s.next, true
}

func (l *Link) Report() Impairments {
	if l == nil {
		return Impairments{}
	}
	return Impairments{CutUp: l.cutUp.Load(), CutDown: l.cutDown.Load(), Random: l.random.Load(), Queue: l.queue.Load(), Slowed: l.slowed.Load()}
}
func (l *Link) blocked(direction uint32) bool {
	if l.Outage.Load()&direction == 0 {
		return false
	}
	if direction == Upstream {
		l.cutUp.Add(1)
	} else {
		l.cutDown.Add(1)
	}
	l.Drops.Add(1)
	return true
}

type datagram struct {
	data []byte
	addr net.Addr
	at   time.Time
	err  error
}

type linkSocket struct {
	net.PacketConn
	link         *Link
	done         chan struct{}
	drained      chan struct{}
	closeOnce    sync.Once
	rx, tx       chan datagram
	sendMu       sync.Mutex
	closing      bool
	nextTX       time.Time
	rngTX, rngRX *rand.Rand
}

func (l *Link) Wrapper() carrier.WrapSocket {
	return func(socket net.PacketConn) net.PacketConn {
		p := &linkSocket{PacketConn: socket, link: l, done: make(chan struct{}), drained: make(chan struct{}),
			rx: make(chan datagram, 1024), tx: make(chan datagram, 1024),
			rngTX: rand.New(rand.NewPCG(l.Seed, 1)), rngRX: rand.New(rand.NewPCG(l.Seed, 2))}
		go p.sender()
		go p.receiver()
		return p
	}
}

func (p *linkSocket) SetReadBuffer(n int) error { return p.PacketConn.(*net.UDPConn).SetReadBuffer(n) }
func (p *linkSocket) SetWriteBuffer(n int) error {
	return p.PacketConn.(*net.UDPConn).SetWriteBuffer(n)
}
func (p *linkSocket) Close() error {
	var err error
	p.closeOnce.Do(func() {
		// A successful UDP WriteTo has put its packet on the emulated
		// link. Closing the sending endpoint should not retroactively
		// erase it (in particular QUIC's final CONNECTION_CLOSE).
		// Keep loss and outage rules and bound the wait even for a
		// stalled underlying socket or a very slow serialization rate.
		p.sendMu.Lock()
		p.closing = true
		p.sendMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
		defer cancel()
		select {
		case p.tx <- datagram{err: net.ErrClosed}:
		case <-p.drained:
		case <-ctx.Done():
		}
		select {
		case <-p.drained:
		case <-ctx.Done():
		}
		close(p.done)
		err = p.PacketConn.Close()
	})
	return err
}

func (p *linkSocket) enqueue(q chan datagram, next *time.Time, rate int64, data []byte, a net.Addr) {
	direction, rng := Upstream, p.rngTX
	if q == p.rx {
		direction, rng = Downstream, p.rngRX
	}
	if p.link.blocked(direction) {
		return
	}
	if p.link.LossPPM > 0 && rng.IntN(1_000_000) < p.link.LossPPM {
		p.link.random.Add(1)
		p.link.Drops.Add(1)
		return
	}
	if cap := p.link.ThrottleKbps.Load(); cap > 0 && (rate == 0 || cap < rate) {
		p.link.slowed.Add(1)
		rate = cap
	}
	now := time.Now()
	at := *next
	if at.Before(now) {
		at = now
	}
	if rate > 0 {
		// Limit long queues independently of the channel's packet limit.
		if at.Sub(now) > max(60*time.Millisecond, 2*p.link.RTT) {
			p.link.queue.Add(1)
			p.link.Drops.Add(1)
			return
		}
		at = at.Add(time.Duration(int64(len(data)) * 8 * 1e6 / rate))
	}
	// FIFO adds only nonnegative delay. It never advances a datagram
	// ahead of the serialization schedule or an earlier queued packet.
	delay := p.link.RTT / 2
	if p.link.Jitter > 0 {
		delay += time.Duration(rng.Int64N(int64(p.link.Jitter) + 1))
	}
	delivery := at
	if direction == Downstream {
		var ok bool
		if delivery, ok = p.link.SharedDown.reserve(at, len(data)); !ok {
			p.link.queue.Add(1)
			p.link.Drops.Add(1)
			return
		}
	}
	d := datagram{data: bytes.Clone(data), addr: a, at: delivery.Add(delay)}
	select {
	case q <- d:
		*next = at
	default:
		p.link.queue.Add(1)
		p.link.Drops.Add(1)
	}
}

func (p *linkSocket) dequeue(q chan datagram) datagram {
	for {
		var d datagram
		select {
		case <-p.done:
			return datagram{err: net.ErrClosed}
		case d = <-q:
		}
		if d.err != nil {
			return d
		}
		if delay := time.Until(d.at); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-p.done:
				timer.Stop()
				return datagram{err: net.ErrClosed}
			}
		}
		direction := Upstream
		if q == p.rx {
			direction = Downstream
		}
		if !p.link.blocked(direction) {
			return d
		}
	}
}

func (p *linkSocket) receiver() {
	buf := make([]byte, 65535)
	var next time.Time
	for {
		n, addr, err := p.PacketConn.ReadFrom(buf)
		if err != nil {
			select {
			case p.rx <- datagram{err: err}:
			case <-p.done:
			}
			return
		}
		p.enqueue(p.rx, &next, p.link.DownKbps, buf[:n], addr)
	}
}
func (p *linkSocket) ReadFrom(buf []byte) (int, net.Addr, error) {
	d := p.dequeue(p.rx)
	return copy(buf, d.data), d.addr, d.err
}

func (p *linkSocket) sender() {
	defer close(p.drained)
	for {
		d := p.dequeue(p.tx)
		if d.err != nil {
			return
		}
		if _, err := p.PacketConn.WriteTo(d.data, d.addr); err != nil {
			// Wake the receiver. Close may already be waiting for this sender.
			p.sendMu.Lock()
			p.closing = true
			p.sendMu.Unlock()
			_ = p.PacketConn.Close()
			return
		}
	}
}
func (p *linkSocket) WriteTo(buf []byte, addr net.Addr) (int, error) {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if p.closing {
		return 0, net.ErrClosed
	}
	p.enqueue(p.tx, &p.nextTX, p.link.UpKbps, buf, addr)
	return len(buf), nil
}
