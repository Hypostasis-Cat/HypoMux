package remoteclient

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Concurrent handshakes avoid stalling on a blocked interface. Only the
// winning authorized QUIC connection requests a UDP mapping on the server.
// A TCP-only interface is never probed, even when UDP is otherwise unavailable.
func (e Exit) udpPath(parent context.Context) (*carrier.Path, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	attempt, stop := context.WithCancel(ctx)
	defer stop()
	var wg sync.WaitGroup
	paths := make(chan *carrier.Path)
	for i, src := range e.Sources {
		if e.transport(i) == carrier.TCP {
			continue
		}
		wg.Go(func() {
			p, err := carrier.DialDatagrams(attempt, src, e.Node, e.Identity, e.Wrap[i])
			if err != nil {
				return
			}
			p.Index, p.Generation = i, 1
			if p.Conn.ConnectionState().SupportsDatagrams.Remote {
				select {
				case paths <- p:
					return
				case <-attempt.Done():
				}
			}
			p.Close()
		})
	}
	go func() { wg.Wait(); close(paths) }()
	p := <-paths
	stop()
	wg.Wait()
	if p == nil {
		return nil, ErrRefused
	}
	end := context.AfterFunc(ctx, p.Close)
	defer end()
	var random [8]byte
	rand.Read(random[:])
	f := wire.Frame{Kind: wire.Associate, Flow: max(1, binary.BigEndian.Uint64(random[:]))}
	if err := f.Write(p.Control); err != nil {
		p.Close()
		return nil, err
	}
	if _, err := wire.Expect(p.Control, wire.OpenOK, f.Flow); err != nil {
		p.Close()
		return nil, err
	}
	return p, nil
}

type udpClient struct {
	Exit
	ctx     context.Context
	cancel  context.CancelCauseFunc
	socket  *net.UDPConn
	peer    atomic.Pointer[netip.AddrPort]
	workers sync.WaitGroup
	paths   carrier.DatagramPaths
	id      uint64
	ticket  wire.Ticket
	hello   sync.Once
	ready   chan struct{}
}

// SOCKS5 authenticates the lifetime TCP connection. RFC 1928 accepts a client
// source address or 0.0.0.0:0. sing-box can instead supply the first target.
// Always pin the observed UDP sender to the authenticated TCP peer's IP.
func (e Exit) serveUDP(parent context.Context, c *net.TCPConn, requested netip.AddrPort, commit func() error) error {
	clientIP := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
	sourceHint := requested.Addr().IsUnspecified() || requested.Addr() == clientIP
	if !e.Public || e.Service.IsValid() || e.Validate() != nil || !clientIP.IsLoopback() ||
		(!e.DualStack && !requested.Addr().Is4()) || (!sourceHint && !e.udpTarget(requested)) {
		return errSOCKS
	}
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(parent)
	// Keep short bursts on loopback from being lost between scheduler ticks.
	_ = socket.SetReadBuffer(1 << 20)
	b := &udpClient{Exit: e, ctx: ctx, cancel: cancel, socket: socket, ready: make(chan struct{})}
	stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
	accepted := false
	defer func() {
		cancel(nil)
		stop()
		_ = socket.Close()
		if accepted {
			_ = c.Close()
		}
		b.workers.Wait()
	}()
	if e.DualStack {
		err = b.startBond()
	} else {
		err = b.startSingle()
	}
	if err != nil {
		return err
	}
	bound := socket.LocalAddr().(*net.UDPAddr).AddrPort()
	if err := c.SetDeadline(time.Time{}); err != nil {
		return err
	}
	if err := commit(); err != nil {
		return err
	}
	accepted = true
	if _, err := c.Write(append([]byte{5, 0, 0, 1}, wire.Target(bound)...)); err != nil {
		return err
	}
	b.workers.Go(func() {
		// EOF, extra bytes or a TCP error terminate all paths together.
		var extra [1]byte
		_, err := c.Read(extra[:])
		cancel(err)
	})
	buf := make([]byte, 65507)
	for {
		n, from, err := socket.ReadFromUDPAddrPort(buf)
		if err != nil {
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return err
		}
		pinned := b.peer.Load()
		if from.Addr() != clientIP || pinned != nil && from != *pinned || n < 10 ||
			buf[0] != 0 || buf[1] != 0 || buf[2] != 0 {
			continue
		}
		header := 10
		if buf[3] == 4 && e.DualStack && n >= 22 {
			header = 22
		} else if buf[3] != 1 {
			continue
		}
		dst, ok := wire.ParseTarget(buf[4:header])
		if !ok || !e.udpTarget(dst) {
			continue
		}
		if pinned == nil {
			if sourceHint && requested.Port() != 0 && requested.Port() != from.Port() || !sourceHint && requested != dst {
				continue
			}
			b.peer.Store(&from)
		}
		b.paths.Dispatch(dst, buf[header:n])
	}
}

func (e Exit) udpTarget(dst netip.AddrPort) bool {
	if dst.Addr() == e.Node.Addr() || e.group != nil && !e.group.permits(dst) {
		return false
	}
	if e.DualStack {
		return policy.DualAddress(dst)
	}
	return policy.PublicAddress(dst)
}

func (b *udpClient) startSingle() error {
	p, err := b.udpPath(b.ctx)
	if err != nil {
		return err
	}
	track := b.Options.Live.UDP(p.Index)
	detach, ok := b.paths.Attach(p, func(n int) { track.Add(uint64(n), 0) })
	if !ok {
		p.Close()
		track.Close()
		return ErrRefused
	}
	track.Up()
	b.workers.Go(func() {
		defer track.Close()
		defer detach()
		b.receiveUDP(p, track, nil)
		b.cancel(ErrRefused)
	})
	return nil
}

func (b *udpClient) receiveUDP(p *carrier.Path, track *flow.Track, bond *carrier.BondDatagrams) {
	var receiver wire.DatagramReceiver
	buf := make([]byte, 65507)
	for {
		var from netip.AddrPort
		var payload []byte
		if bond != nil {
			var err error
			from, payload, err = bond.Receive(b.ctx, p)
			if err != nil {
				return
			}
		} else {
			frame, err := p.Conn.ReceiveDatagram(b.ctx)
			if err != nil {
				return
			}
			var ok bool
			from, payload, ok = receiver.Accept(frame)
			if !ok {
				continue
			}
		}
		pinned := b.peer.Load()
		if pinned == nil || !b.udpTarget(from) {
			continue
		}
		buf[3] = 1
		if from.Addr().Is6() {
			buf[3] = 4
		}
		header := 4 + copy(buf[4:], wire.Target(from))
		copy(buf[header:], payload)
		if _, err := b.socket.WriteToUDPAddrPort(buf[:header+len(payload)], *pinned); err != nil {
			b.cancel(err)
			return
		}
		track.Add(0, uint64(len(payload)))
		if !b.DualStack && track != nil {
			track.RTT(p.Stats().SmoothedRTT)
		}
	}
}
