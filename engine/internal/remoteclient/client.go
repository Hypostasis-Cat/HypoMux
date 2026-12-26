// Package remoteclient maps one immutable, authenticated exit to one or
// more explicitly authorized network interfaces. There is no direct dial.
package remoteclient

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

type Exit struct {
	Node, Service netip.AddrPort
	Identity      *tls.Config
	Sources       []carrier.Source
	Options       flow.Options
	Wrap          [wire.MaxPaths]carrier.WrapSocket
}

func (e Exit) Validate() error {
	if e.Identity == nil || wire.Target(e.Service) == nil {
		return errors.New("incomplete remote exit")
	}
	if err := e.Options.Validate(); err != nil {
		return err
	}
	return carrier.Validate(e.Sources, e.Node)
}

type connection struct {
	Exit
	id      uint64
	ticket  wire.Ticket
	paths   chan *carrier.Path
	ready   chan struct{}
	answers chan error
}

func (c *connection) bind(ctx context.Context, index int, generation uint32) (*carrier.Path, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	p, err := carrier.Dial(ctx, c.Sources[index], c.Node, c.Identity, c.Wrap[index])
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, p.Close)
	defer stop()
	ok := false
	defer func() {
		if !ok {
			p.Close()
		}
	}()
	p.Index, p.Generation = index, generation
	deadline, _ := ctx.Deadline()
	if err = p.Deadline(deadline); err != nil {
		return nil, err
	}
	first := index == 0 && generation == 1
	request := wire.Frame{Kind: wire.Join, Flow: c.id, Body: c.ticket.JoinBody(byte(index), generation)}
	reply := wire.JoinOK
	if first {
		request.Kind, request.Body = wire.Hello, []byte{byte(len(c.Sources))}
		reply = wire.Welcome
	}
	if err = request.Write(p.Control); err != nil {
		return nil, err
	}
	data, err := wire.Expect(p.Control, reply, c.id)
	if err != nil {
		return nil, err
	}
	if first {
		copy(c.ticket[:], data)
	}
	if err = (wire.Frame{Kind: wire.Bind, Flow: c.id, Body: []byte{byte(index)}}).Write(p.Data); err != nil {
		return nil, err
	}
	ok = true
	return p, nil
}

var ErrRefused = errors.New("fixed service refused the request")

func (c *connection) open(p *carrier.Path) error {
	if err := p.Deadline(time.Now().Add(6 * time.Second)); err != nil {
		return err
	}
	if err := (wire.Frame{Kind: wire.Open, Flow: c.id, Body: wire.Target(c.Service)}).Write(p.Control); err != nil {
		return err
	}
	f, err := wire.Read(p.Control)
	if err != nil {
		return err
	}
	if f.Flow != c.id {
		return wire.ErrProtocol
	}
	if f.Kind == wire.OpenErr {
		return ErrRefused
	}
	if f.Kind != wire.OpenOK {
		return wire.ErrProtocol
	}
	return nil
}

// A replacement uses only JOIN on the original ticket and the same source.
// This loop must never send HELLO again, even after total path loss.
func (c *connection) maintain(ctx context.Context, p *carrier.Path) {
	index := p.Index
	for gen := uint32(1); ctx.Err() == nil && gen <= 4096; gen++ {
		if gen != 1 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
			var err error
			p, err = c.bind(ctx, index, gen)
			if err != nil {
				continue
			}
		}
		stop := context.AfterFunc(ctx, p.Close)
		err := c.open(p)
		if gen == 1 {
			c.answers <- err
		}
		if err == nil {
			select {
			case <-c.ready:
			case <-ctx.Done():
				p.Close()
				stop()
				return
			}
			if err = (wire.Frame{Kind: wire.Ready, Flow: c.id}).Write(p.Control); err == nil && p.Deadline(time.Time{}) == nil {
				select {
				case c.paths <- p:
					select {
					case <-p.Conn.Context().Done():
					case <-ctx.Done():
					}
				case <-ctx.Done():
				}
			}
		}
		stop()
		p.Close()
		if errors.Is(err, ErrRefused) || errors.Is(err, wire.ErrProtocol) {
			return
		}
	}
}

// Bridge acknowledges SOCKS only after OPEN_OK. It owns the local socket
// after a successful ready callback. Before that the caller can send an error.
func (e Exit) Bridge(parent context.Context, socket *net.TCPConn, ready func() error) (flow.Stats, error) {
	if err := e.Validate(); err != nil {
		return flow.Stats{}, err
	}
	var random [8]byte
	rand.Read(random[:])
	ctx, cancel := context.WithCancel(parent)
	var slots sync.WaitGroup
	defer func() { cancel(); slots.Wait() }()
	c := connection{Exit: e, id: max(1, binary.BigEndian.Uint64(random[:])),
		ready: make(chan struct{}), paths: make(chan *carrier.Path), answers: make(chan error, len(e.Sources))}
	// No OPEN until every selected source has completed authenticated JOIN.
	setup, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	initial := make([]*carrier.Path, 0, len(e.Sources))
	for i := range e.Sources {
		p, err := c.bind(setup, i, 1)
		if err != nil {
			for _, prev := range initial {
				prev.Close()
			}
			return flow.Stats{}, fmt.Errorf("path %d handshake: %w", i, err)
		}
		initial = append(initial, p)
	}
	for _, p := range initial {
		slots.Go(func() { c.maintain(ctx, p) })
	}
	// OPEN is idempotent within the session. Losing an OK on one path does
	// not strand a valid reply on another or trigger a second target dial.
	for i := range initial {
		select {
		case <-setup.Done():
			return flow.Stats{}, setup.Err()
		case err := <-c.answers:
			if err != nil {
				if errors.Is(err, ErrRefused) || i == len(initial)-1 {
					return flow.Stats{}, err
				}
				continue
			}
			if err = ready(); err != nil {
				return flow.Stats{}, err
			}
			close(c.ready)
			return flow.Run(ctx, socket, c.id, false, len(initial), c.paths, e.Options)
		}
	}
	return flow.Stats{}, ErrRefused
}
