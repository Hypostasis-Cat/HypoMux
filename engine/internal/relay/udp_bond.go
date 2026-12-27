package relay

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// v3 gives each association exactly one stable egress socket per address
// family, regardless of how many interfaces join or reconnect.
type udpBond struct {
	udpAssociation
	ctx        context.Context
	cancel     context.CancelCauseFunc
	id         uint64
	ticket     wire.Ticket
	device     [32]byte
	count      int
	generation [wire.MaxPaths]uint32 // Server.mu
	paths      carrier.DatagramPaths
	workers    sync.WaitGroup
	writeMu    sync.Mutex // serialize new peers and socket creation
	sock6      net.PacketConn
}

func (s *Server) registerUDP(parent context.Context, p *carrier.Path, device [32]byte, f wire.Frame) (*udpBond, wire.Frame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := wire.Frame{Flow: f.Flow}
	if parent.Err() != nil || s.cfg.Options.Budget.Exhausted() {
		return nil, reply
	}
	var b *udpBond
	switch f.Kind {
	case wire.UDPBond, wire.UDPBondMode:
		count, first, mode, err := wire.ParseBegin(f)
		if err != nil ||
			len(s.sessions)+s.udpSessions >= s.cfg.MaxSessions || !s.claimFlow(f.Flow) {
			return nil, reply
		}
		ctx, cancel := context.WithCancelCause(parent)
		b = &udpBond{ctx: ctx, cancel: cancel, id: f.Flow, device: device, count: count,
			udpAssociation: udpAssociation{node: s.cfg.PublicIP, dual: true, opts: s.cfg.Options,
				peers: make(map[netip.AddrPort]udpPeer),
				stats: flow.Stats{ID: fmt.Sprintf("%016x", f.Flow), Paths: make([]flow.PathStats, count)}}}
		b.paths.BondingMode = mode
		b.idle = time.AfterFunc(b.opts.IdleTimeout, func() { cancel(flow.ErrIdle) })
		rand.Read(b.ticket[:])
		if s.bonds == nil {
			s.bonds = make(map[wire.Ticket]*udpBond)
		}
		s.bonds[b.ticket] = b
		s.udpSessions++
		p.Index, p.Generation = first, 1
		reply.Kind, reply.Body = wire.Welcome, b.ticket[:]
		s.group.Go(func() { s.runUDPBond(b) })
	case wire.UDPJoin:
		f.Kind = wire.Join // identical body format, separate ticket namespace
		key, index, generation, err := wire.ParseJoin(f)
		b = s.bonds[key]
		if err != nil || b == nil || b.ctx.Err() != nil || device != b.device ||
			b.id != f.Flow || int(index) >= b.count || generation <= b.generation[index] || generation > 4096 {
			return nil, reply
		}
		p.Index, p.Generation = int(index), generation
		reply.Kind = wire.JoinOK
	default:
		return nil, reply
	}
	b.generation[p.Index] = p.Generation
	b.workers.Add(1)
	return b, reply
}

func (s *Server) runUDPBond(b *udpBond) {
	if s.cfg.Lifetime > 0 {
		stop := time.AfterFunc(s.cfg.Lifetime, func() { b.cancel(context.DeadlineExceeded) })
		defer stop.Stop()
	}
	check := time.NewTicker(250 * time.Millisecond)
	defer check.Stop()
	for b.ctx.Err() == nil {
		select {
		case <-b.ctx.Done():
		case <-check.C:
			if b.paths.Expired() {
				b.cancel(context.DeadlineExceeded)
			}
		}
	}
	s.mu.Lock()
	delete(s.bonds, b.ticket)
	s.seen[b.id] = time.Now().Add(s.cfg.Lifetime + time.Minute)
	s.mu.Unlock()
	b.workers.Wait()
	b.idle.Stop()
	s.mu.Lock()
	s.udpSessions--
	s.mu.Unlock()
	if s.cfg.Result != nil {
		err := context.Cause(b.ctx)
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		s.cfg.Result(b.stats, err)
	}
}

func (s *Server) serveUDPBond(parent context.Context, p *carrier.Path, device [32]byte, f wire.Frame) {
	if p.TCP() || !p.Conn.ConnectionState().SupportsDatagrams.Remote {
		return
	}
	b, reply := s.registerUDP(parent, p, device, f)
	if b == nil {
		return
	}
	defer b.workers.Done()
	stop := context.AfterFunc(b.ctx, p.Close)
	defer stop()
	// A prior generation may still have a packet in flight to the origin.
	// Drain that write before acknowledging JOIN and retire its downlink.
	b.writeMu.Lock()
	s.mu.Lock()
	current := b.generation[p.Index] == p.Generation
	s.mu.Unlock()
	if !current || b.ctx.Err() != nil {
		b.writeMu.Unlock()
		return
	}
	bond := new(carrier.BondDatagrams)
	detach, ok := b.paths.AttachBond(p, bond, func(n int) {
		b.mu.Lock()
		b.stats.Sent += uint64(n)
		b.stats.Paths[p.Index].Delivered += uint64(n)
		b.mu.Unlock()
		b.idle.Reset(b.opts.IdleTimeout)
	})
	b.writeMu.Unlock()
	if !ok {
		return
	}
	defer detach()
	if reply.Write(p.Control) != nil || p.Deadline(time.Time{}) != nil {
		if f.Kind != wire.UDPJoin {
			b.cancel(wire.ErrProtocol)
		}
		return
	}
	b.mu.Lock()
	stats := &b.stats.Paths[p.Index]
	stats.Generation = max(stats.Generation, p.Generation)
	b.mu.Unlock()
	b.workers.Go(func() { s.readUDPControl(b, p) })
	ctx, cancel := context.WithCancel(b.ctx)
	defer cancel()
	off := context.AfterFunc(p.Conn.Context(), cancel)
	defer off()
	for {
		dst, data, err := bond.Receive(ctx, p)
		if err != nil {
			return
		}
		if !policy.DualAddress(dst) || dst.Addr() == b.node || dst.Addr() == s.cfg.Listen.Addr() {
			continue
		}
		if !b.opts.WriteLimit.Wait(ctx, len(data)) || ctx.Err() != nil {
			return
		}
		s.writeUDP(b, p, dst, data)
	}
}

// Heartbeats detect black holes faster than the QUIC idle timeout. Only a
// current generation may request an orderly close of the entire association.
func (s *Server) readUDPControl(b *udpBond, p *carrier.Path) {
	defer func() {
		if b.ctx.Err() != nil {
			p.Close()
		} else {
			p.Abort()
		}
	}()
	for {
		if p.Deadline(time.Now().Add(3*time.Second)) != nil {
			return
		}
		f, err := wire.Read(p.Control)
		if err != nil || f.Flow != b.id {
			return
		}
		if f.Kind == wire.UDPClose {
			s.mu.Lock()
			if b.generation[p.Index] == p.Generation {
				b.cancel(nil)
			}
			s.mu.Unlock()
			return
		}
		if f.Kind != wire.UDPPing || f.Write(p.Control) != nil {
			return
		}
		b.paths.Alive(p)
	}
}

func (s *Server) writeUDP(b *udpBond, p *carrier.Path, dst netip.AddrPort, data []byte) {
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	// Pacing or a concurrent stream may have delayed this packet past JOIN.
	s.mu.Lock()
	current := b.generation[p.Index] == p.Generation
	s.mu.Unlock()
	if !current || b.ctx.Err() != nil || p.Conn.Context().Err() != nil {
		return
	}
	peer, allowed := b.allow(dst)
	if !allowed {
		return
	}
	socket, listen := &b.sock, s.listenUDP
	if dst.Addr().Is6() {
		socket, listen = &b.sock6, s.listenUDP6
		if listen == nil {
			listen = func() (net.PacketConn, error) { return net.ListenUDP("udp6", nil) }
		}
	}
	if *socket == nil {
		conn, err := listen()
		if err != nil {
			return
		}
		if udp, ok := conn.(*net.UDPConn); ok {
			_ = udp.SetReadBuffer(1 << 20)
		}
		*socket = conn
		context.AfterFunc(b.ctx, func() { _ = conn.Close() })
		b.workers.Go(func() { b.readOrigin(conn) })
	}
	if !b.opts.Budget.Take(uint64(len(data))) {
		b.cancel(flow.ErrQuota)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, err := (*socket).WriteTo(data, net.UDPAddrFromAddrPort(dst)); err != nil {
		delete(b.peers, dst)
		return
	}
	peer.lastSeen = time.Now()
	b.peers[dst] = peer
	b.stats.Received += uint64(len(data))
	b.stats.Paths[p.Index].Received += uint64(len(data))
	b.idle.Reset(b.opts.IdleTimeout)
}

func (b *udpBond) readOrigin(conn net.PacketConn) {
	buf := make([]byte, 65507)
	for {
		n, from, err := conn.ReadFrom(buf)
		if err != nil {
			b.cancel(err)
			return
		}
		src := from.(*net.UDPAddr).AddrPort()
		if n > wire.MaxUDP || src.Addr().Is6() && n > wire.MaxUDP6 || !b.acceptReply(src) {
			continue
		}
		if !b.opts.ReadLimit.Wait(b.ctx, n) || b.ctx.Err() != nil {
			return
		}
		if !b.opts.Budget.Take(uint64(n)) {
			b.cancel(flow.ErrQuota)
			return
		}
		b.paths.Dispatch(src, buf[:n])
	}
}
