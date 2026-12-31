// Package relay implements the paired gateway and fixed lab node. A ticket belongs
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
	"os"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

const (
	DefaultSessions = 64
	MaxSessions     = 512
	DefaultIdle     = 5 * time.Minute
)

type Config struct {
	Listen    netip.AddrPort
	Identity  *tls.Config
	Transport string // empty preserves QUIC-only listeners
	// Without PublicIP only a local, synthetic target is permitted.
	// A real fixed destination must be identical at both endpoints.
	PublicIP netip.Addr
	// Dynamic explicitly grants a paired device public IPv4 egress. The
	// absence of a fixed target never implies this permission.
	Dynamic          bool
	DualStack        bool   // requires Dynamic and a v3 dual-stack grant
	Egress6Interface string // optional v3 outbound TCP/UDP interface, IPv6 only
	Service, Target  netip.AddrPort
	Options          flow.Options
	UDPSendBudget    *carrier.SendBudget
	MaxSessions      int
	Lifetime         time.Duration
	Result           func(flow.Stats, error)
}

type Server struct {
	cfg         Config
	listener    *carrier.Listener
	tcp         net.Listener
	dialTCP     func(context.Context, string, string) (net.Conn, error)
	listenUDP   func() (net.PacketConn, error)
	listenUDP6  func() (net.PacketConn, error)
	bonds       map[wire.Ticket]*udpBond
	mu          sync.Mutex
	udpSessions int
	sessions    map[wire.Ticket]*session
	seen        map[uint64]time.Time
	lastPrune   time.Time
	samples     int
	since       time.Time
	group       sync.WaitGroup
}

type session struct {
	ctx        context.Context
	stop       context.CancelFunc
	id         uint64
	count      int
	mode       string
	device     [sha256.Size]byte
	ticket     wire.Ticket
	generation [wire.MaxPaths]uint32 // protected by Server.mu
	bind       sync.Once
	target     netip.AddrPort // immutable after request is closed
	request    chan struct{}
	opened     chan struct{}
	openErr    error
	paths      chan *carrier.Path
}

func Listen(cfg Config) (*Server, error) {
	if cfg.DualStack && !cfg.Dynamic {
		return nil, policy.ErrTarget
	}
	if cfg.Egress6Interface != "" && !cfg.DualStack {
		return nil, errors.New("-egress6-interface requires a dual-stack gateway")
	}
	if err := cfg.Options.Validate(); err != nil {
		return nil, err
	}
	if cfg.Dynamic {
		if !policy.PublicNode(cfg.PublicIP) || cfg.Target != (netip.AddrPort{}) || cfg.Service != (netip.AddrPort{}) {
			return nil, policy.ErrTarget
		}
		if cfg.Options.Budget == nil {
			cfg.Options.Budget = flow.NewMeter()
		}
		if cfg.Options.IdleTimeout == 0 {
			cfg.Options.IdleTimeout = DefaultIdle
		}
		if cfg.MaxSessions == 0 {
			cfg.MaxSessions = DefaultSessions
		}
	} else if cfg.PublicIP.IsValid() {
		if cfg.Service != cfg.Target || cfg.Listen.Addr() == cfg.Target.Addr() || cfg.Options.Budget == nil {
			return nil, policy.ErrTarget
		}
		if err := policy.PublicTarget(cfg.PublicIP, cfg.Target); err != nil {
			return nil, err
		}
	} else if !cfg.Target.Addr().Is4() || !cfg.Target.Addr().IsLoopback() || cfg.Target.Port() < 1024 ||
		!cfg.Service.Addr().Is4() || wire.Target(cfg.Service) == nil {
		return nil, errors.New("expected a fixed, unprivileged IPv4 loopback target and service")
	}
	if cfg.MaxSessions == 0 {
		cfg.MaxSessions = 4
	}
	if cfg.Lifetime == 0 && cfg.Options.IdleTimeout == 0 {
		cfg.Lifetime = 5 * time.Minute
	}
	if cfg.MaxSessions < 1 || cfg.MaxSessions > MaxSessions || cfg.Lifetime != 0 && (cfg.Lifetime < time.Second || cfg.Lifetime > time.Hour) {
		return nil, errors.New("invalid session limits")
	}
	if !carrier.ValidTransport(cfg.Transport) {
		return nil, errors.New("invalid relay transport")
	}
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	s := &Server{cfg: cfg, dialTCP: dialer.DialContext, listenUDP: listenGatewayUDP, sessions: make(map[wire.Ticket]*session), seen: make(map[uint64]time.Time)}
	if name := cfg.Egress6Interface; name != "" {
		if err := s.configureEgress6(name, dialer); err != nil {
			return nil, fmt.Errorf("-egress6-interface %q: %w", name, err)
		}
	}
	var err error
	switch cfg.Transport {
	case carrier.TCP:
		s.tcp, err = carrier.ListenTCP(cfg.Listen, cfg.Identity)
	case carrier.Auto:
		s.listener, s.tcp, err = listenAuto(cfg, carrier.ListenTCP)
	default:
		s.listener, err = carrier.ListenWithBudget(cfg.Listen, cfg.Identity, cfg.UDPSendBudget)
	}
	if err != nil {
		return nil, err
	}
	return s, nil
}

// TCP and UDP can have different excluded port ranges on Windows. For port
// zero, alternate which socket picks the port and keep it open until the
// other one has bound. An explicitly configured port must never move.
func listenAuto(cfg Config, listenTCP func(netip.AddrPort, *tls.Config) (net.Listener, error)) (*carrier.Listener, net.Listener, error) {
	var err error
	for attempt := range 16 {
		var udp *carrier.Listener
		var tcp net.Listener
		if attempt%2 == 0 {
			udp, err = carrier.ListenWithBudget(cfg.Listen, cfg.Identity, cfg.UDPSendBudget)
			if err != nil {
				return nil, nil, err
			}
			tcp, err = listenTCP(udp.Addr().(*net.UDPAddr).AddrPort(), cfg.Identity)
			if err == nil {
				return udp, tcp, nil
			}
			_ = udp.Close()
		} else {
			tcp, err = listenTCP(cfg.Listen, cfg.Identity)
			if err != nil {
				return nil, nil, err
			}
			udp, err = carrier.ListenWithBudget(tcp.Addr().(*net.TCPAddr).AddrPort(), cfg.Identity, cfg.UDPSendBudget)
			if err == nil {
				return udp, tcp, nil
			}
			_ = tcp.Close()
		}
		var op *os.SyscallError
		if cfg.Listen.Port() != 0 || !errors.As(err, &op) || op.Syscall != "bind" {
			break
		}
	}
	return nil, nil, err
}

func (s *Server) Addr() netip.AddrPort {
	if s.listener != nil {
		return s.listener.Addr().(*net.UDPAddr).AddrPort()
	}
	return s.tcp.Addr().(*net.TCPAddr).AddrPort()
}

func (s *Server) Serve(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer func() {
		cancel()
		if s.listener != nil {
			_ = s.listener.Close()
		}
		if s.tcp != nil {
			_ = s.tcp.Close()
		}
		s.group.Wait()
	}()
	// UDP associations occupy a worker throughout their session. Retain
	// additional capacity for new handshakes, probes and path rejoins.
	pathsPerSession := 1
	if s.cfg.DualStack {
		pathsPerSession = wire.MaxPaths
	}
	slots := make(chan struct{}, 32+pathsPerSession*s.cfg.MaxSessions)
	failed := make(chan error, 2)
	if s.listener != nil {
		s.group.Go(func() { failed <- s.acceptQUIC(ctx, slots) })
	}
	if s.tcp != nil {
		s.group.Go(func() { failed <- s.acceptTCP(ctx, slots) })
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-failed:
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
}

func (s *Server) acceptQUIC(ctx context.Context, slots chan struct{}) error {
	for {
		q, err := s.listener.Accept(ctx)
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
			s.group.Go(func() {
				defer func() { <-slots }()
				cs := q.ConnectionState()
				if cs.Used0RTT || len(cs.TLS.PeerCertificates) != 1 {
					_ = q.CloseWithError(1, "pairing required")
					return
				}
				s.accept(ctx, &carrier.Path{Conn: q}, sha256.Sum256(cs.TLS.PeerCertificates[0].Raw))
			})
		default:
			_ = q.CloseWithError(1, "busy")
		}
	}
}

func (s *Server) acceptTCP(ctx context.Context, slots chan struct{}) error {
	for {
		conn, err := s.tcp.Accept()
		if err != nil {
			return err
		}
		select {
		case slots <- struct{}{}:
			s.group.Go(func() {
				defer func() { <-slots }()
				t := conn.(*tls.Conn)
				handshake, cancel := context.WithTimeout(ctx, 4*time.Second)
				p, err := carrier.NewTCPPath(handshake, t)
				cancel()
				if err != nil {
					_ = conn.Close()
					return
				}
				s.accept(ctx, p, sha256.Sum256(t.ConnectionState().PeerCertificates[0].Raw))
			})
		default:
			_ = conn.Close()
		}
	}
}

// TCP and UDP share one ID space. Zero expiry marks live flows. The caller
// holds Server.mu and leaves a tombstone when the flow ends.
func (s *Server) claimFlow(id uint64) bool {
	now := time.Now()
	if expiry, seen := s.seen[id]; seen && (expiry.IsZero() || now.Before(expiry)) {
		return false
	}
	if len(s.seen) >= 4096 && now.Sub(s.lastPrune) >= time.Second {
		for id, expires := range s.seen {
			if !expires.IsZero() && !now.Before(expires) {
				delete(s.seen, id)
			}
		}
		s.lastPrune = now
	}
	if len(s.seen) >= 16384 {
		return false
	}
	s.seen[id] = time.Time{}
	return true
}

// The map contains only server-issued random tickets. A JOIN can never
// create a session. An old ticket after restart cannot replay OPEN.
func (s *Server) register(ctx context.Context, device [32]byte, f wire.Frame, p *carrier.Path) (*session, wire.Frame, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := wire.Frame{Flow: f.Flow}
	switch f.Kind {
	case wire.Hello, wire.HelloAt, wire.HelloMode:
		count, first, mode, err := wire.ParseBegin(f)
		if err != nil || len(s.sessions)+s.udpSessions >= s.cfg.MaxSessions {
			return nil, reply, wire.ErrProtocol
		}
		if !s.claimFlow(f.Flow) {
			return nil, reply, wire.ErrProtocol
		}
		var sessionCtx context.Context
		var stop context.CancelFunc
		if s.cfg.Lifetime > 0 {
			sessionCtx, stop = context.WithTimeout(ctx, s.cfg.Lifetime)
		} else {
			sessionCtx, stop = context.WithCancel(ctx)
		}
		e := &session{ctx: sessionCtx, stop: stop, id: f.Flow, count: count, mode: mode, device: device,
			request: make(chan struct{}), opened: make(chan struct{}), paths: make(chan *carrier.Path)}
		rand.Read(e.ticket[:])
		p.Index, p.Generation = first, 1
		e.generation[first] = 1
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

// Every path, including a later JOIN, must name the exact same destination.
// The synthetic lab translates its fixed service address to a loopback socket.
func (s *Server) bindTarget(e *session, raw []byte) bool {
	target := s.cfg.Target
	if s.cfg.Dynamic {
		var ok bool
		target, ok = wire.ParseTarget(raw)
		allowed := policy.PublicAddress
		if s.cfg.DualStack {
			allowed = policy.DualAddress
		}
		if !ok || !allowed(target) || target.Addr() == s.cfg.PublicIP || target.Addr() == s.cfg.Listen.Addr() {
			return false
		}
	} else if !bytes.Equal(raw, wire.Target(s.cfg.Service)) {
		return false
	}
	e.bind.Do(func() {
		e.target = target
		close(e.request)
	})
	return target == e.target
}

// One goroutine, independent of every individual path, owns this dial and
// the target socket until both directions finish or the session expires.
func (s *Server) run(e *session) {
	defer func() {
		e.stop()
		s.mu.Lock()
		delete(s.sessions, e.ticket)
		s.seen[e.id] = time.Now().Add(s.cfg.Lifetime + time.Minute)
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
		check := policy.PublicTarget
		if s.cfg.DualStack {
			check = policy.DualTarget
		}
		if err := check(s.cfg.PublicIP, e.target); err != nil {
			e.openErr = err
			close(e.opened)
			return
		}
	}
	network := "tcp4"
	if e.target.Addr().Is6() {
		network = "tcp6"
	}
	socket, err := s.dialTCP(e.ctx, network, e.target.String())
	e.openErr = err
	close(e.opened)
	if err != nil {
		if s.cfg.Result != nil {
			s.cfg.Result(flow.Stats{ID: fmt.Sprintf("%016x", e.id)}, errors.New("target unavailable"))
		}
		return
	}
	opts := s.cfg.Options
	opts.BondingMode = e.mode
	stats, err := flow.Run(e.ctx, socket.(*net.TCPConn), e.id, true, e.count, e.paths, opts)
	if s.cfg.Result != nil {
		s.cfg.Result(stats, err)
	}
}

// probe neither allocates a session nor requests a TCP connection to the
// destination. Only a pinned device may echo one fixed-size random sample.
// Cap that diagnostic traffic separately at 1 MiB per direction per minute.
func (s *Server) probe(ctrl carrier.Stream, f wire.Frame) error {
	expected := wire.Target(s.cfg.Service)
	if s.cfg.DualStack {
		expected = make([]byte, 18)
	} else if s.cfg.Dynamic {
		expected = make([]byte, 6)
	}
	if len(expected) == 0 || !bytes.Equal(f.Body, expected) || s.cfg.Options.Budget.Exhausted() ||
		!s.cfg.Dynamic && s.cfg.PublicIP.IsValid() && policy.PublicTarget(s.cfg.PublicIP, s.cfg.Target) != nil {
		return wire.ErrProtocol
	}
	s.mu.Lock()
	if time.Since(s.since) >= time.Minute {
		s.since, s.samples = time.Now(), 0
	}
	allowed := s.samples < (1<<20)/wire.ProbeSize
	if allowed {
		s.samples++
	}
	s.mu.Unlock()
	if !allowed {
		return flow.ErrQuota
	}
	if err := (wire.Frame{Kind: wire.ProbeOK, Flow: f.Flow}).Write(ctrl); err != nil {
		return err
	}
	payload, err := wire.Expect(ctrl, wire.Sample, f.Flow)
	if err != nil {
		return err
	}
	return (wire.Frame{Kind: wire.Sample, Flow: f.Flow, Body: payload}).Write(ctrl)
}

func (s *Server) accept(parent context.Context, p *carrier.Path, device [32]byte) {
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
	if !p.TCP() {
		ctrl, err := p.Conn.AcceptStream(ctx)
		if err != nil || ctrl.StreamID() != 0 {
			return
		}
		p.Control = ctrl
	}
	ctrl := p.Control
	if err := p.Deadline(deadline); err != nil {
		return
	}
	f, err := wire.Read(ctrl)
	if err != nil {
		return
	}
	if f.Kind == wire.UDPBond || f.Kind == wire.UDPBondMode || f.Kind == wire.UDPJoin {
		if s.cfg.Dynamic && s.cfg.DualStack {
			s.serveUDPBond(parent, p, device, f)
		}
		return
	}
	if f.Kind == wire.Associate {
		if s.cfg.Dynamic && !s.cfg.DualStack {
			s.serveUDP(parent, p, f)
		}
		return
	}
	if f.Kind == wire.Probe {
		if s.probe(ctrl, f) != nil {
			return
		}
		// A standalone probe closes here. Automatic selection can reuse
		// the winning socket, avoiding a second handshake.
		f, err = wire.Read(ctrl)
		if err != nil {
			return
		}
	}
	e, reply, err := s.register(parent, device, f, p)
	if err != nil || reply.Write(ctrl) != nil {
		return
	}
	if !p.TCP() {
		stream, err := p.Conn.AcceptStream(ctx)
		if err != nil || stream.StreamID() != 4 {
			return
		}
		p.Data = stream
		if p.Deadline(deadline) != nil {
			return
		}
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
	if !s.bindTarget(e, dest) {
		reject(2)
		return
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
