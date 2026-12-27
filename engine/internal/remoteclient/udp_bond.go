package remoteclient

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Every eligible adapter gets a QUIC connection. The first authenticated
// one requests the mapping. Even after a complete outage the others can
// only JOIN that mapping, never replay its creation on a different server.
func (b *udpClient) startBond() error {
	b.paths.BondingMode = b.Options.BondingMode
	var random [8]byte
	rand.Read(random[:])
	b.id = max(1, binary.BigEndian.Uint64(random[:]))
	results := make(chan bool, len(b.Sources))
	count := 0
	for i := range b.Sources {
		if b.transport(i) == carrier.TCP {
			continue
		}
		count++
		b.workers.Go(func() { b.maintainUDP(i, results) })
	}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for range count {
		select {
		case <-timeout.C:
			return ErrRefused
		case <-b.ctx.Done():
			return context.Cause(b.ctx)
		case ok := <-results:
			if !ok {
				continue
			}
			close(b.ready)
			b.workers.Go(func() {
				tick := time.NewTicker(250 * time.Millisecond)
				defer tick.Stop()
				for {
					select {
					case <-b.ctx.Done():
						return
					case <-tick.C:
						if b.paths.Expired() {
							b.cancel(ErrRefused)
							return
						}
					}
				}
			})
			return nil
		}
	}
	return ErrRefused
}

func (b *udpClient) dialUDP(index int, gen uint32) (*carrier.Path, error) {
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Second)
	defer cancel()
	p, err := carrier.DialDatagrams(ctx, b.Sources[index], b.Node, b.Identity, b.Wrap[index])
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, p.Close)
	defer stop()
	deadline, _ := ctx.Deadline()
	if !p.Conn.ConnectionState().SupportsDatagrams.Remote || p.Deadline(deadline) != nil {
		p.Close()
		return nil, ErrRefused
	}
	p.Index, p.Generation = index, gen
	first := false
	b.hello.Do(func() {
		first = true
		var f wire.Frame
		f, err = wire.Begin(b.id, len(b.Sources), index, b.Options.BondingMode, true)
		if err == nil {
			err = f.Write(p.Control)
		}
		if err == nil {
			var body []byte
			body, err = wire.Expect(p.Control, wire.Welcome, b.id)
			copy(b.ticket[:], body)
		}
		if err != nil {
			b.cancel(err)
		}
	})
	if !first && b.ctx.Err() == nil {
		f := wire.Frame{Kind: wire.UDPJoin, Flow: b.id, Body: b.ticket.JoinBody(byte(index), gen)}
		if err = f.Write(p.Control); err == nil {
			_, err = wire.Expect(p.Control, wire.JoinOK, b.id)
		}
	}
	if err != nil || ctx.Err() != nil || p.Deadline(time.Time{}) != nil {
		p.Close()
		return nil, ErrRefused
	}
	return p, nil
}

func (b *udpClient) maintainUDP(index int, results chan<- bool) {
	track := b.Options.Live.UDP(index)
	defer track.Close()
	const initial = 150 * time.Millisecond
	backoff := initial
	for gen := uint32(1); gen <= 4096 && b.ctx.Err() == nil; gen++ {
		if gen != 1 {
			select {
			case <-b.ctx.Done():
				return
			case <-time.After(backoff + time.Duration(b.id%uint64(backoff/4))):
			}
			backoff = min(2*backoff, 2*time.Second)
		}
		p, err := b.dialUDP(index, gen)
		if err != nil {
			if b.ctx.Err() != nil {
				return
			}
			track.Down()
			if gen == 1 {
				results <- false
				select {
				case <-b.ctx.Done():
					return
				case <-b.ready:
				}
			}
			continue
		}
		bond := new(carrier.BondDatagrams)
		detach, ok := b.paths.AttachBond(p, bond, func(n int) { track.Add(uint64(n), 0) })
		if !ok {
			p.Close()
			b.cancel(wire.ErrProtocol)
			return
		}
		track.Up()
		track.RTT(p.Stats().SmoothedRTT)
		if gen == 1 {
			results <- true
		}
		backoff = initial
		done := make(chan struct{})
		go func() { defer close(done); b.heartbeat(p, track) }()
		b.receiveUDP(p, track, bond)
		<-done
		var remote *quic.ApplicationError
		if errors.As(context.Cause(p.Conn.Context()), &remote) && remote.Remote && remote.ErrorCode == 0 {
			// The gateway explicitly released the association (idle/quota).
			b.cancel(ErrRefused)
		}
		detach()
		if b.ctx.Err() == nil {
			track.Down()
		}
	}
}

// The data stream never waits for heartbeats. A dead link is retired and
// retried independently, with no retransmission of application datagrams.
func (b *udpClient) heartbeat(p *carrier.Path, track *flow.Track) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-p.Done():
			return
		case <-b.ctx.Done():
			_ = p.Deadline(time.Now().Add(200 * time.Millisecond))
			if (wire.Frame{Kind: wire.UDPClose, Flow: b.id}).Write(p.Control) == nil {
				_, _ = wire.Read(p.Control) // allow close to reach the server
			}
			return
		case <-tick.C:
			ping := wire.Frame{Kind: wire.UDPPing, Flow: b.id}
			if p.Deadline(time.Now().Add(1500*time.Millisecond)) != nil || ping.Write(p.Control) != nil {
				p.Abort()
				return
			}
			if _, err := wire.Expect(p.Control, wire.UDPPing, b.id); err != nil {
				p.Abort()
				return
			}
			b.paths.Alive(p)
			track.RTT(p.Stats().SmoothedRTT)
		}
	}
}
