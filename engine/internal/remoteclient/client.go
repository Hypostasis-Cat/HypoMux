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
	"slices"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

type Exit struct {
	group         *serverGroup // desktop-managed routes only, never inherited by a candidate
	Node, Service netip.AddrPort
	Public        bool // paired with a public gateway, zero Service only for managed SOCKS
	DualStack     bool // v3 public IPv4 + IPv6 egress over the same IPv4 uplinks
	Identity      *tls.Config
	Sources       []carrier.Source
	Transports    []string // parallel to Sources, omitted for legacy QUIC plans
	Options       flow.Options
	Wrap          [wire.MaxPaths]carrier.WrapSocket
	choices       *pathChoices // shared only by copies of one loaded exit
}

func (e Exit) Validate() error {
	if (e.DualStack && !e.Public) || (!e.DualStack && e.Service.Addr().Is6()) {
		return errors.New("address family outside the paired grant")
	}
	if e.Identity == nil || (wire.Target(e.Service) == nil && !(e.Public && e.Service == (netip.AddrPort{}))) {
		return errors.New("incomplete remote exit")
	}
	if len(e.Transports) != 0 && len(e.Transports) != len(e.Sources) {
		return errors.New("path transport count mismatch")
	}
	for _, transport := range e.Transports {
		if !carrier.ValidTransport(transport) && !(e.Public && transport == Split) {
			return errors.New("invalid path transport")
		}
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

func (e Exit) transport(index int) string {
	if len(e.Transports) == 0 {
		return carrier.QUIC
	}
	return e.Transports[index]
}

func (c *connection) bind(ctx context.Context, p *carrier.Path, index int, generation uint32, first bool) error {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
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
	if err := p.Deadline(deadline); err != nil {
		return err
	}
	request := wire.Frame{Kind: wire.Join, Flow: c.id, Body: c.ticket.JoinBody(byte(index), generation)}
	reply := wire.JoinOK
	if first {
		var err error
		request, err = wire.Begin(c.id, len(c.Sources), index, c.Options.BondingMode, false)
		if err != nil {
			return err
		}
		reply = wire.Welcome
	}
	if err := request.Write(p.Control); err != nil {
		return err
	}
	data, err := wire.Expect(p.Control, reply, c.id)
	if err != nil {
		return err
	}
	if first {
		copy(c.ticket[:], data)
	}
	if err = (wire.Frame{Kind: wire.Bind, Flow: c.id, Body: []byte{byte(index)}}).Write(p.Data); err != nil {
		return err
	}
	ok = true
	return nil
}

var ErrRefused = errors.New("remote service refused the request")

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
func (c *connection) maintain(ctx context.Context, index int, p *carrier.Path) {
	transport := c.transport(index)
	auto := transport == carrier.Auto
	previousTCP := p != nil && p.TCP()
	const firstRetry = 150 * time.Millisecond
	backoff := firstRetry
	start := uint32(1)
	if p == nil {
		// An optional slot that missed startup may only JOIN a live session.
		// Its first BIND might already have consumed generation 1.
		select {
		case <-c.ready:
			start = 2
		case <-ctx.Done():
			return
		}
	}
	for gen := start; gen <= 4096; gen++ {
		if ctx.Err() != nil {
			if p != nil {
				p.Close()
			}
			return
		}
		if gen != 1 {
			wait := backoff
			if transport == Split || auto {
				// A missing NIC can affect every live flow. Spread retries
				// by the random flow ID and cap the delay below the grace
				// period so a returning path can still rescue the session.
				wait += time.Duration(c.id % uint64(backoff/4))
				backoff = min(2*backoff, 2*time.Second)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			// Losing a live automatic path tries the other carrier on that
			// same interface. Only JOIN is sent, never a second target dial.
			retry, cancel := context.WithTimeout(ctx, 3*time.Second)
			var err error
			if auto {
				// Race only handshakes. Only the winner consumes a generation.
				preferred := carrier.TCP
				if previousTCP {
					preferred = carrier.QUIC
				}
				p, err = c.raceDial(retry, index, preferred)
			} else {
				p, err = dial(retry, c.Sources[index], c.Node, c.Identity, transport, c.Wrap[index])
			}
			if err == nil {
				err = c.bind(retry, p, index, gen, false)
			}
			cancel()
			if err != nil {
				continue
			}
		}
		stop := context.AfterFunc(ctx, p.Close)
		err := c.open(p)
		if err != nil && !errors.Is(err, ErrRefused) && ctx.Err() == nil {
			c.Options.FailedTCP(index)
		}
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
					backoff = firstRetry
					if auto {
						if gen > 1 {
							c.remember(index, p)
						}
						p, gen = c.watchAuto(ctx, index, p, gen)
						previousTCP = p.TCP()
					} else {
						select {
						case <-p.Done():
						case <-ctx.Done():
						}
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

func (e Exit) flexible(index int) bool {
	mode := e.transport(index)
	return mode == Split || e.Public && (mode == carrier.Auto || e.Options.BondingMode == wire.ModeFailover)
}

// Public auto and split paths can join independently. In failover mode
// a pinned carrier is still enforced on its slot, but a missing primary
// must not prevent a healthy standby from opening the session.
func (c *connection) initial(ctx context.Context) ([]*carrier.Path, error) {
	attempts := make([]sample, len(c.Sources))
	var group sync.WaitGroup
	for i, src := range c.Sources {
		if c.flexible(i) {
			continue
		}
		group.Go(func() {
			mode := c.transport(i)
			if mode == carrier.Auto {
				attempts[i] = c.automatic(ctx, i)
				return
			}
			attempts[i].path, attempts[i].err = dial(ctx, src, c.Node, c.Identity, mode, c.Wrap[i])
		})
	}
	group.Wait()
	var initial []*carrier.Path
	success := false
	defer func() {
		if !success {
			for _, a := range attempts {
				if a.path != nil {
					a.path.Close()
				}
			}
		}
	}()
	for i, a := range attempts {
		if a.err != nil {
			c.Options.FailedTCP(i)
		}
		if a.err != nil && c.transport(i) != carrier.Auto {
			return nil, fmt.Errorf("path %d handshake: %w", i, a.err)
		}
	}
	for i, a := range attempts {
		if a.err != nil || a.path == nil {
			continue
		}
		if err := c.bind(ctx, a.path, i, 1, len(initial) == 0); err != nil {
			c.Options.FailedTCP(i)
			// After HELLO the ticket is unique. Never create a second
			// session if the original WELCOME was lost.
			if len(initial) == 0 || c.transport(i) != carrier.Auto {
				return nil, fmt.Errorf("path %d bind: %w", i, err)
			}
			continue
		}
		initial = append(initial, a.path)
	}
	if len(initial) == 0 && !(c.Public && (c.Options.BondingMode == wire.ModeFailover || slices.Contains(c.Transports, Split) || slices.Contains(c.Transports, carrier.Auto))) {
		return nil, fmt.Errorf("no authorized path available: %w", attempts[0].err)
	}
	success = true
	return initial, nil
}

// The fastest authenticated optional path can start the flow while slower
// interfaces finish dialing. Once publishes either the original ticket or
// a terminal HELLO error to every other path. Never replay a lost WELCOME.
func (c *connection) startFlexible(ctx, setup context.Context, slots *sync.WaitGroup, needHello bool) int {
	var hello sync.Once
	var helloErr error
	count := 0
	for i := range c.Sources {
		if !c.flexible(i) {
			continue
		}
		mode := c.transport(i)
		count++
		slots.Go(func() {
			var p *carrier.Path
			var err error
			if mode == carrier.Auto {
				a := c.automatic(setup, i)
				p, err = a.path, a.err
			} else {
				p, err = dial(setup, c.Sources[i], c.Node, c.Identity, mode, c.Wrap[i])
			}
			first := false
			if err == nil && needHello {
				hello.Do(func() {
					first = true
					helloErr = c.bind(setup, p, i, 1, true)
				})
				if helloErr != nil {
					if first {
						c.Options.FailedTCP(i)
					}
					if !first {
						p.Close()
					}
					c.answers <- helloErr
					return
				}
			}
			if err == nil && !first {
				err = c.bind(setup, p, i, 1, false)
			}
			if err != nil {
				if ctx.Err() == nil {
					c.Options.FailedTCP(i)
				}
				c.answers <- fmt.Errorf("path %d startup: %w", i, err)
				p = nil
			}
			c.maintain(ctx, i, p)
		})
	}
	return count
}

// Bridge acknowledges SOCKS only after OPEN_OK. It owns the local socket
// after a successful ready callback. Before that the caller can send an error.
func (e Exit) Bridge(parent context.Context, socket *net.TCPConn, ready func() error) (flow.Stats, error) {
	if wire.Target(e.Service) == nil {
		return flow.Stats{}, wire.ErrProtocol
	}
	if err := e.Validate(); err != nil {
		return flow.Stats{}, err
	}
	defer e.Options.BeginTCP(len(e.Sources))()
	for i, mode := range e.Transports {
		if mode == carrier.Auto {
			e.Options.Degraded[i] = make(chan flow.Degradation, 1)
		}
	}
	var random [8]byte
	rand.Read(random[:])
	ctx, cancel := context.WithCancel(parent)
	var slots sync.WaitGroup
	defer func() { cancel(); slots.Wait() }()
	c := connection{Exit: e, id: max(1, binary.BigEndian.Uint64(random[:])),
		ready: make(chan struct{}), paths: make(chan *carrier.Path), answers: make(chan error, len(e.Sources))}
	// No OPEN until every mandatory source has authenticated.
	setup, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	initial, err := c.initial(setup)
	if err != nil {
		return flow.Stats{}, err
	}
	for _, p := range initial {
		slots.Go(func() { c.maintain(ctx, p.Index, p) })
	}
	count := len(initial) + c.startFlexible(ctx, setup, &slots, len(initial) == 0)
	// OPEN is idempotent within the session. Losing an OK on one path does
	// not strand a valid reply on another or trigger a second target dial.
	for i := range count {
		select {
		case <-setup.Done():
			return flow.Stats{}, setup.Err()
		case err := <-c.answers:
			if err != nil {
				if errors.Is(err, ErrRefused) || i == count-1 {
					return flow.Stats{}, err
				}
				continue
			}
			if err = ready(); err != nil {
				return flow.Stats{}, err
			}
			close(c.ready)
			return flow.Run(ctx, socket, c.id, false, len(e.Sources), c.paths, e.Options)
		}
	}
	return flow.Stats{}, ErrRefused
}
