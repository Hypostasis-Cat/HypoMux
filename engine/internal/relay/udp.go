package relay

import (
	"context"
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

func listenGatewayUDP() (net.PacketConn, error) {
	return net.ListenUDP("udp4", nil)
}

// A dedicated, paired QUIC connection owns exactly one UDP association.
// It cannot attach a stream to a TCP session or share another client's socket.
func (s *Server) serveUDP(parent context.Context, p *carrier.Path, f wire.Frame) {
	if !s.cfg.Dynamic || p.TCP() || !p.Conn.ConnectionState().SupportsDatagrams.Remote || s.cfg.Options.Budget.Exhausted() {
		return
	}
	s.mu.Lock()
	if len(s.sessions)+s.udpSessions >= s.cfg.MaxSessions {
		s.mu.Unlock()
		return
	}
	s.udpSessions++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.udpSessions--
		s.mu.Unlock()
	}()
	sock, err := s.listenUDP()
	if err != nil {
		return
	}
	defer sock.Close()
	if (wire.Frame{Kind: wire.OpenOK, Flow: f.Flow}).Write(p.Control) != nil || p.Deadline(time.Time{}) != nil {
		return
	}
	if s.cfg.Lifetime != 0 {
		var stop context.CancelFunc
		parent, stop = context.WithTimeout(parent, s.cfg.Lifetime)
		defer stop()
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	onDisconnect := context.AfterFunc(p.Conn.Context(), func() { cancel(context.Cause(p.Conn.Context())) })
	defer onDisconnect()
	// Close both transports to interrupt blocked reads, writes and pacing.
	stop := context.AfterFunc(ctx, func() { _ = sock.Close(); p.Close() })
	defer stop()
	a := udpAssociation{node: s.cfg.PublicIP, opts: s.cfg.Options, sock: sock, path: p,
		peers: make(map[netip.AddrPort]udpPeer), stats: flow.Stats{ID: fmt.Sprintf("%016x", f.Flow)}}
	a.idle = time.AfterFunc(a.opts.IdleTimeout, func() { cancel(flow.ErrIdle) })
	defer a.idle.Stop()
	var wg sync.WaitGroup
	wg.Go(func() { cancel(a.fromOrigin(ctx)) })
	cancel(a.toOrigin(ctx))
	wg.Wait()
	if s.cfg.Result != nil {
		err := context.Cause(ctx)
		var closed *quic.ApplicationError
		if errors.As(err, &closed) && closed.ErrorCode == 0 {
			err = nil
		}
		s.cfg.Result(a.stats, err)
	}
}

type udpAssociation struct {
	node  netip.Addr
	dual  bool
	path  *carrier.Path
	sock  net.PacketConn
	opts  flow.Options
	stats flow.Stats
	idle  *time.Timer
	mu    sync.Mutex
	peers map[netip.AddrPort]udpPeer
}

const (
	maxUDPPeers = 64
	udpPeerIdle = time.Minute
)

type udpPeer struct {
	lastSeen time.Time
	checked  time.Time
}

// Only an outbound packet can add a peer. Expire inactive return paths
// independently of the idle timeout for the entire association.
func (a *udpAssociation) allow(dst netip.AddrPort) (udpPeer, bool) {
	a.mu.Lock()
	peer, known := a.peers[dst]
	if !known && len(a.peers) >= maxUDPPeers {
		for addr, entry := range a.peers {
			if time.Since(entry.lastSeen) >= udpPeerIdle {
				delete(a.peers, addr)
			}
		}
	}
	full := !known && len(a.peers) >= maxUDPPeers
	a.mu.Unlock()
	if full {
		return udpPeer{}, false
	}
	// Recheck local addresses periodically even on an active UDP tuple.
	if time.Since(peer.checked) >= time.Second {
		validate := policy.PublicTarget
		if a.dual {
			validate = policy.DualTarget
		}
		if validate(a.node, dst) != nil {
			return udpPeer{}, false
		}
		peer.checked = time.Now()
	}
	return peer, true
}

// Download-only traffic must keep an existing peer alive even if the
// client sends no further requests. Late packets cannot reopen a mapping.
func (a *udpAssociation) acceptReply(src netip.AddrPort) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	peer, known := a.peers[src]
	if !known || time.Since(peer.lastSeen) >= udpPeerIdle {
		return false
	}
	peer.lastSeen = time.Now()
	a.peers[src] = peer
	return true
}

func (a *udpAssociation) toOrigin(ctx context.Context) error {
	var receiver wire.DatagramReceiver
	for {
		frame, err := a.path.Conn.ReceiveDatagram(ctx)
		if err != nil {
			return err
		}
		dst, payload, ok := receiver.Accept(frame)
		if !ok || !policy.PublicAddress(dst) || dst.Addr() == a.node {
			continue
		}
		if !a.opts.WriteLimit.Wait(ctx, len(payload)) || ctx.Err() != nil {
			return ctx.Err()
		}
		peer, allowed := a.allow(dst)
		if !allowed {
			continue
		}
		if !a.opts.Budget.Take(uint64(len(payload))) {
			return flow.ErrQuota
		}
		a.mu.Lock()
		_, err = a.sock.WriteTo(payload, net.UDPAddrFromAddrPort(dst))
		if err == nil {
			peer.lastSeen = time.Now()
			a.peers[dst] = peer
		} else {
			delete(a.peers, dst)
		}
		a.mu.Unlock()
		if err == nil {
			a.stats.Received += uint64(len(payload))
			a.idle.Reset(a.opts.IdleTimeout)
		}
	}
}

func (a *udpAssociation) fromOrigin(ctx context.Context) error {
	var sender wire.DatagramSender
	buf := make([]byte, 65507)
	for {
		n, from, err := a.sock.ReadFrom(buf)
		if err != nil {
			return err
		}
		if n > wire.MaxUDP {
			continue
		}
		src := from.(*net.UDPAddr).AddrPort()
		if !a.acceptReply(src) {
			continue
		}
		if !a.opts.ReadLimit.Wait(ctx, n) || ctx.Err() != nil {
			return ctx.Err()
		}
		if !a.opts.Budget.Take(uint64(n)) {
			return flow.ErrQuota
		}
		if err := sender.Send(src, buf[:n], a.path.Conn.SendDatagram); err != nil {
			return err
		}
		a.stats.Sent += uint64(n)
		a.idle.Reset(a.opts.IdleTimeout)
	}
}
