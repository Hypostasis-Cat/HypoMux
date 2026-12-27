//go:build wanbenchmark

package relay

import (
	"context"
	"crypto/sha3"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
)

// This address is a wire label only. Never dial or send a datagram to it.
// It has to pass the production v3 external-address policy on both sides.
var wanLabel = netip.MustParseAddrPort("1.1.1.1:17443")

const (
	wanBlock        = 1024 // one QUIC datagram, including sequence number
	wanLifetime     = 90 * time.Second
	wanMaxMiB       = 24
	wanMaxBudget    = 500
	wanMaxTimeout   = 14 * time.Minute
	wanHalfMiBCode  = 512
	wanMaxMbps      = 500
	wanLongBudget   = 6150 // application bytes plus request/receipt headroom
	wanLongLifetime = 3 * time.Minute
	wanLongTimeout  = 24 * time.Minute
	wanBurstCode    = 0xffff // private extended UDP upload marker, never an offered rate
)

type wanRequest [16]byte

func wanAllowedMiB(n int) bool {
	return n >= 1 && n <= 6 || n == 8 || n == 12 || n == 16 || n == wanMaxMiB
}

func wanLongSize(n int) bool {
	switch n {
	case 32, 48, 64, 96, 128, 160, 192, 224, 256, 288, 320, 384, 448:
		return true
	}
	return false
}

func wanLongRate(mbps int) bool {
	switch mbps {
	case 12, 24, 32, 40, 48, 56, 64, 72, 80, 96, 112, 128:
		return true
	}
	return false
}

// This version is private to the opt-in benchmark; no production wire
// frames change. Legacy peers reject the extended marker.
func (r wanRequest) extended() bool { return r[3] == '4' }
func wanLimit(long bool) time.Duration {
	if long {
		return wanLongLifetime
	}
	return wanLifetime
}

// Retain the original MiB units, including the reserved code 512 for
// 512 KiB. Reject all unknown codes before allocating any payload buffers.
func (r wanRequest) blocks() int {
	size := int(binary.BigEndian.Uint16(r[4:]))
	if size == wanHalfMiBCode {
		return size
	}
	if !wanAllowedMiB(size) && !(r.extended() && wanLongSize(size)) {
		return 0
	}
	return size * 1024
}
func (r wanRequest) rate() int    { return int(binary.BigEndian.Uint16(r[6:])) }
func (r wanRequest) upload() bool { return string(r[:3]) == "HMU" }
func (r wanRequest) burst() bool  { return r.extended() && r.upload() && r.rate() == wanBurstCode }
func wanBurstSize(mib int) bool   { return mib == 48 || mib == 64 || mib == 96 }
func (r wanRequest) valid(udp bool) bool {
	if r.extended() {
		if r.blocks() == 0 || (string(r[:3]) != "HMW" && !r.upload()) {
			return false
		}
		if !udp {
			return r.rate() == 0
		}
		if r.burst() {
			return wanBurstSize(r.blocks() / 1024)
		}
		return wanLongRate(r.rate()) && r.duration(r.blocks()) <= wanLongLifetime-10*time.Second
	}
	if udp && r.blocks() >= 8*1024 && r.rate() != 12 && r.rate() != 24 {
		return false
	}
	return (string(r[:4]) == "HMW3" || string(r[:4]) == "HMU3") && r.blocks() > 0 &&
		(udp && r.rate() >= 1 && r.rate() <= wanMaxMbps || !udp && r.rate() == 0)
}

func (r wanRequest) duration(packets int) time.Duration {
	return time.Duration(packets) * wanBlock * 8 * time.Microsecond / time.Duration(r.rate())
}

func newWANServer(bind netip.AddrPort, public netip.Addr, paired *tls.Config, allow []netip.Addr, budget *flow.Budget) (*Server, error) {
	return listenWANServer(bind, public, paired, allow, budget, carrier.Auto)
}

func listenWANServer(bind netip.AddrPort, public netip.Addr, paired *tls.Config, allow []netip.Addr, budget *flow.Budget, transport string) (*Server, error) {
	return listenWANProfile(bind, public, paired, allow, budget, transport, false)
}

func listenWANProfile(bind netip.AddrPort, public netip.Addr, paired *tls.Config, allow []netip.Addr, budget *flow.Budget, transport string, long bool) (*Server, error) {
	return listenWANProfileCap(bind, public, paired, allow, budget, transport, long, 0)
}

func listenWANProfileCap(bind netip.AddrPort, public netip.Addr, paired *tls.Config, allow []netip.Addr, budget *flow.Budget, transport string, long bool, downCap int) (*Server, error) {
	if len(allow) == 0 || budget == nil || budget.Exhausted() {
		return nil, errors.New("source allowlist and finite budget required")
	}
	// Both quic-go and crypto/tls expose the real source here. Returning
	// nil keeps the existing TLS 1.3 pin and client-certificate checks.
	cfg := paired.Clone()
	cfg.GetConfigForClient = func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		if h.Conn != nil {
			a, err := netip.ParseAddrPort(h.Conn.RemoteAddr().String())
			if err == nil && slices.Contains(allow, a.Addr().Unmap()) {
				return nil, nil
			}
		}
		return nil, errors.New("source refused")
	}
	config := Config{
		Listen: bind, PublicIP: public, Identity: cfg, Dynamic: true, DualStack: true, Transport: transport,
		Options:  flow.Options{Selection: flow.Adaptive, Budget: budget, IdleTimeout: 15 * time.Second},
		Lifetime: wanLimit(long), MaxSessions: 2,
	}
	var s *Server
	var err error
	if downCap == 0 {
		s, err = Listen(config)
	} else {
		s, err = wanPacedServer(config, allow, downCap)
	}
	if err != nil {
		return nil, err
	}
	// Install all three hooks before Serve. No hostname, destination or
	// port from the peer is ever passed into a system dial or write.
	s.dialTCP = func(ctx context.Context, network, address string) (net.Conn, error) {
		return wanTCPOrigin(ctx, network, address, long)
	}
	s.listenUDP = func() (net.PacketConn, error) {
		return &wanUDPOrigin{server: s, request: make(chan wanRequest, 1), closed: make(chan struct{}), long: long}, nil
	}
	s.listenUDP6 = func() (net.PacketConn, error) { return nil, errors.New("no IPv6 origin") }
	return s, nil
}

// flow.Run requires *net.TCPConn. Make a private loopback pair, close its
// ephemeral listener before returning, and write exactly one verified stream.
func wanTCPOrigin(ctx context.Context, network, address string, long bool) (net.Conn, error) {
	if network != "tcp4" || address != wanLabel.String() {
		return nil, errors.New("unknown test label")
	}
	l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(udpLoop))
	if err != nil {
		return nil, err
	}
	defer l.Close()
	l.SetDeadline(time.Now().Add(2 * time.Second))
	c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp4", l.Addr().String())
	if err != nil {
		return nil, err
	}
	origin, err := l.AcceptTCP()
	if err != nil || origin.RemoteAddr().String() != c.LocalAddr().String() {
		c.Close()
		if origin != nil {
			origin.Close()
		}
		return nil, errors.New("loopback pair failed")
	}
	go func() {
		defer origin.Close()
		stop := context.AfterFunc(ctx, func() { origin.Close() })
		defer stop()
		origin.SetDeadline(time.Now().Add(wanLimit(long)))
		var req wanRequest
		if _, err := io.ReadFull(origin, req[:]); err != nil || !req.valid(false) || req.extended() && !long {
			return
		}
		if req.upload() {
			wanReceiveTCP(origin, req)
			return
		}
		var extra [1]byte
		if n, err := origin.Read(extra[:]); n != 0 || err != io.EOF {
			return
		}
		if wanSendTCP(origin, req) == nil {
			origin.CloseWrite()
		}
	}()
	return c, nil
}

// This in-memory origin replaces the outbound socket, not the QUIC paths.
// A single request schedules a bounded, paced download with no retransmits.
// Only the relay reader owns the pacing state.
type wanUDPOrigin struct {
	long            bool
	server          *Server
	upload          wanUDPReceive
	bound           wanRequest // WriteTo is serialized by udpBond.writeMu
	request         chan wanRequest
	once, closeOnce sync.Once
	closed          chan struct{}
	req             wanRequest
	start           time.Time
	seq             int
	packet          [wanBlock]byte
}

func (u *wanUDPOrigin) WriteTo(b []byte, to net.Addr) (int, error) {
	addr, ok := to.(*net.UDPAddr)
	if !ok || addr.AddrPort() != wanLabel || len(b) < len(wanRequest{}) || !wanRequest(b).valid(true) {
		return 0, errors.New("invalid UDP test request")
	}
	req := wanRequest(b)
	if req.extended() && !u.long || req.upload() && len(b) != wanBlock || !req.upload() && len(b) != len(req) {
		return 0, errors.New("invalid UDP length")
	}
	u.once.Do(func() {
		u.bound = req
		if req.upload() {
			u.upload.init(req)
		}
		u.request <- req
	})
	if req != u.bound || req.upload() && !u.upload.accept(b) {
		return 0, errors.New("invalid upload payload")
	}
	return len(b), nil
}

func (u *wanUDPOrigin) ReadFrom(b []byte) (int, net.Addr, error) {
	if u.start.IsZero() {
		select {
		case <-u.closed:
			return 0, nil, net.ErrClosed
		case u.req = <-u.request:
		}
		if !u.req.upload() {
			copy(u.packet[4:], sha3.SumSHAKE256(u.req[:], wanBlock-4))
		}
		u.start = time.Now()
	}
	if u.req.upload() {
		return u.replyUDP(b)
	}
	if u.seq >= u.req.blocks() {
		<-u.closed
		return 0, nil, net.ErrClosed
	}
	if wait := time.Until(u.start.Add(u.req.duration(u.seq))); wait > 0 {
		select {
		case <-u.closed:
			return 0, nil, net.ErrClosed
		case <-time.After(wait):
		}
	}
	binary.BigEndian.PutUint32(u.packet[:], uint32(u.seq))
	u.seq++
	return copy(b, u.packet[:]), net.UDPAddrFromAddrPort(wanLabel), nil
}

func (u *wanUDPOrigin) Close() error                   { u.closeOnce.Do(func() { close(u.closed) }); return nil }
func (*wanUDPOrigin) LocalAddr() net.Addr              { return net.UDPAddrFromAddrPort(udpLoop) }
func (*wanUDPOrigin) SetDeadline(time.Time) error      { return errors.ErrUnsupported }
func (*wanUDPOrigin) SetReadDeadline(time.Time) error  { return errors.ErrUnsupported }
func (*wanUDPOrigin) SetWriteDeadline(time.Time) error { return errors.ErrUnsupported }
