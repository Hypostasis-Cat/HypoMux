// Package relay implements the fixed-destination lab node. A ticket belongs
// to one authenticated device, one live instance and exactly one TCP dial.
package relay

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

type Config struct {
	Listen   netip.AddrPort
	Identity *tls.Config
	// Without PublicIP only a local, synthetic target is permitted.
	// A real fixed destination must be identical at both endpoints.
	PublicIP        netip.Addr
	Service, Target netip.AddrPort
	Options         flow.Options
	UDPSendBudget   *carrier.SendBudget
	MaxSessions     int
	Lifetime        time.Duration
	Result          func(flow.Stats, error)
}

type Server struct {
	cfg      Config
	listener *carrier.Listener
	dialTCP  func(context.Context, string, string) (net.Conn, error)
	mu       sync.Mutex
	sessions map[wire.Ticket]*session
	seen     map[uint64]time.Time
	group    sync.WaitGroup
}

type session struct {
	ctx        context.Context
	stop       context.CancelFunc
	id         uint64
	count      int
	device     [sha256.Size]byte
	ticket     wire.Ticket
	generation [wire.MaxPaths]uint32 // protected by Server.mu
	request    chan struct{}
	opened     chan struct{}
	openErr    error
	paths      chan *carrier.Path
}

func Listen(cfg Config) (*Server, error) {
	if err := cfg.Options.Validate(); err != nil {
		return nil, err
	}
	if cfg.PublicIP.IsValid() {
		if cfg.Service != cfg.Target || cfg.Listen.Addr() == cfg.Target.Addr() || cfg.Options.Budget == nil {
			return nil, policy.ErrTarget
		}
		if err := policy.PublicTarget(cfg.PublicIP, cfg.Target); err != nil {
			return nil, err
		}
	} else if !cfg.Target.Addr().Is4() || !cfg.Target.Addr().IsLoopback() || cfg.Target.Port() < 1024 ||
		wire.Target(cfg.Service) == nil {
		return nil, errors.New("expected a fixed, unprivileged IPv4 loopback target and service")
	}
	if cfg.MaxSessions == 0 {
		cfg.MaxSessions = 4
	}
	if cfg.Lifetime == 0 {
		cfg.Lifetime = 5 * time.Minute
	}
	if cfg.MaxSessions < 1 || cfg.MaxSessions > 8 || cfg.Lifetime < time.Second || cfg.Lifetime > time.Hour {
		return nil, errors.New("invalid session limits")
	}
	ln, err := carrier.ListenWithBudget(cfg.Listen, cfg.Identity, cfg.UDPSendBudget)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	return &Server{cfg: cfg, listener: ln, dialTCP: dialer.DialContext, sessions: make(map[wire.Ticket]*session), seen: make(map[uint64]time.Time)}, nil
}

func (s *Server) Addr() netip.AddrPort { return s.listener.Addr().(*net.UDPAddr).AddrPort() }

func (s *Server) Serve(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer func() { cancel(); _ = s.listener.Close(); s.group.Wait() }()
	slots := make(chan struct{}, 32)
	for {
		q, err := s.listener.Accept(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
			s.group.Go(func() { defer func() { <-slots }(); s.accept(ctx, q) })
		default:
			_ = q.CloseWithError(1, "busy")
		}
	}
}

// The map contains only server-issued random tickets. A JOIN can never
// create a session. An old ticket after restart cannot replay OPEN.
func (s *Server) register(ctx context.Context, device [32]byte, f wire.Frame, p *carrier.Path) (*session, wire.Frame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := wire.Frame{Flow: f.Flow}
	switch f.Kind {
	case wire.Hello:
		if len(f.Body) != 1 || f.Body[0] == 0 || f.Body[0] > wire.MaxPaths || len(s.sessions) >= s.cfg.MaxSessions {
			return nil, reply, wire.ErrProtocol
		}
		// The listener pins one client leaf. Keep a bounded tombstone for
		// the entire allowed session lifetime, even on failed target dials.
		now := time.Now()
		if now.Before(s.seen[f.Flow]) {
			return nil, reply, wire.ErrProtocol
		}
		if len(s.seen) >= 4096 {
			for id, expires := range s.seen {
				if !now.Before(expires) {
					delete(s.seen, id)
				}
			}
			if len(s.seen) >= 4096 {
				return nil, reply, wire.ErrProtocol
			}
		}
		s.seen[f.Flow] = now.Add(s.cfg.Lifetime + time.Minute)
		sessionCtx, stop := context.WithTimeout(ctx, s.cfg.Lifetime)
		e := &session{ctx: sessionCtx, stop: stop, id: f.Flow, count: int(f.Body[0]), device: device,
			request: make(chan struct{}, 1), opened: make(chan struct{}), paths: make(chan *carrier.Path)}
		rand.Read(e.ticket[:])
		p.Index, p.Generation = 0, 1
		e.generation[0] = 1
		s.sessions[e.ticket] = e
		reply.Kind, reply.Body = wire.Welcome, e.ticket[:]
		s.group.Go(func() { s.run(e) })
		return e, reply, nil
	case wire.Join:
		key, index, generation, err := wire.ParseJoin(f)
		if err != nil {
			return nil, reply, err
		}
		e := s.sessions[key]
		if e == nil || e.device != device || e.ctx.Err() != nil || f.Flow != e.id || int(index) >= e.count ||
			generation <= e.generation[index] || generation > 4096 {
			return nil, reply, wire.ErrProtocol
		}
		e.generation[index] = generation
		p.Index, p.Generation = int(index), generation
		reply.Kind = wire.JoinOK
		return e, reply, nil
	default:
		return nil, reply, wire.ErrProtocol
	}
}

// One goroutine, independent of every individual path, owns this dial and
// the target socket until both directions finish or the session expires.
func (s *Server) run(e *session) {
	defer func() {
		e.stop()
		s.mu.Lock()
		delete(s.sessions, e.ticket)
		s.mu.Unlock()
	}()
	select {
	case <-e.ctx.Done():
		return
	case <-time.After(12 * time.Second):
		return
	case <-e.request:
	}
	if s.cfg.Options.Budget.Exhausted() {
		e.openErr = flow.ErrQuota
		close(e.opened)
		return
	}
	if s.cfg.PublicIP.IsValid() {
		if err := policy.PublicTarget(s.cfg.PublicIP, s.cfg.Target); err != nil {
			e.openErr = err
			close(e.opened)
			return
		}
	}
	socket, err := s.dialTCP(e.ctx, "tcp4", s.cfg.Target.String())
	e.openErr = err
	close(e.opened)
	if err != nil {
		if s.cfg.Result != nil {
			s.cfg.Result(flow.Stats{ID: fmt.Sprintf("%016x", e.id)}, errors.New("fixed target unavailable"))
		}
		return
	}
	stats, err := flow.Run(e.ctx, socket.(*net.TCPConn), e.id, true, e.count, e.paths, s.cfg.Options)
	if s.cfg.Result != nil {
		s.cfg.Result(stats, err)
	}
}

func (s *Server) accept(parent context.Context, q *quic.Conn) {
	p := &carrier.Path{Conn: q}
	// Stop an incomplete frame read on shutdown as well as a pending
	// AcceptStream. Attached paths are managed by the flow coordinator.
	stop := context.AfterFunc(parent, p.Close)
	defer stop()
	owned := true
	defer func() {
		if owned {
			p.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	ctrl, err := q.AcceptStream(ctx)
	if err != nil || ctrl.StreamID() != 0 {
		return
	}
	p.Control = ctrl
	if err = p.Deadline(deadline); err != nil {
		return
	}
	f, err := wire.Read(ctrl)
	if err != nil {
		return
	}
	cs := q.ConnectionState()
	if cs.Used0RTT || len(cs.TLS.PeerCertificates) != 1 {
		return
	}
	e, reply, err := s.register(parent, sha256.Sum256(cs.TLS.PeerCertificates[0].Raw), f, p)
	if err != nil || reply.Write(ctrl) != nil {
		return
	}
	p.Data, err = q.AcceptStream(ctx)
	if err != nil || p.Data.StreamID() != 4 || p.Deadline(deadline) != nil {
		return
	}
	bind, err := wire.Expect(p.Data, wire.Bind, e.id)
	if err != nil || int(bind[0]) != p.Index {
		return
	}
	dest, err := wire.Expect(ctrl, wire.Open, e.id)
	if err != nil {
		return
	}
	reject := func(code byte) {
		_ = (wire.Frame{Kind: wire.OpenErr, Flow: e.id, Body: []byte{code}}).Write(ctrl)
		// Wait briefly for the peer to see the error before closing QUIC.
		_ = ctrl.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		_, _ = wire.Read(ctrl)
	}
	if !bytes.Equal(dest, wire.Target(s.cfg.Service)) {
		reject(2)
		return
	}
	select {
	case e.request <- struct{}{}:
	default:
	}
	select {
	case <-e.opened:
		if e.openErr != nil {
			reject(5)
			return
		}
	case <-ctx.Done():
		return
	case <-e.ctx.Done():
		reject(1)
		return
	}
	if (wire.Frame{Kind: wire.OpenOK, Flow: e.id}).Write(ctrl) != nil {
		return
	}
	if _, err = wire.Expect(ctrl, wire.Ready, e.id); err != nil || p.Deadline(time.Time{}) != nil {
		return
	}
	select {
	case e.paths <- p:
		owned = false
	case <-e.ctx.Done():
	case <-ctx.Done():
	}
}
