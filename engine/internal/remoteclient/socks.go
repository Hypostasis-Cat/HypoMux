package remoteclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/policy"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Credentials are scoped to one loopback exit, separate from existing
// unauthenticated local proxy and non-secret application rate labels.
type Credentials struct{ User, Password string }

func NewCredentials() Credentials { return Credentials{User: rand.Text(), Password: rand.Text()} }
func (a Credentials) valid() bool {
	return len(a.User) > 0 && len(a.User) <= 255 && len(a.Password) >= 16 && len(a.Password) <= 255
}

var errSOCKS = errors.New("loopback SOCKS request rejected")

func reply(c net.Conn, code byte) error {
	_, err := c.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

func readField(c net.Conn) ([]byte, error) {
	var n [1]byte
	if _, err := io.ReadFull(c, n[:]); err != nil {
		return nil, err
	}
	if n[0] == 0 {
		return nil, errSOCKS
	}
	v := make([]byte, n[0])
	_, err := io.ReadFull(c, v)
	return v, err
}

func authenticate(c net.Conn, a Credentials) error {
	var v [1]byte
	if _, err := io.ReadFull(c, v[:]); err != nil || v[0] != 5 {
		return errSOCKS
	}
	methods, err := readField(c)
	if err != nil || !bytes.Contains(methods, []byte{2}) {
		_, _ = c.Write([]byte{5, 255})
		return errSOCKS
	}
	if _, err = c.Write([]byte{5, 2}); err != nil {
		return err
	}
	if _, err = io.ReadFull(c, v[:]); err != nil || v[0] != 1 {
		return errSOCKS
	}
	user, err := readField(c)
	if err != nil {
		return err
	}
	pass, err := readField(c)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(user, []byte(a.User))&subtle.ConstantTimeCompare(pass, []byte(a.Password)) != 1 {
		_, _ = c.Write([]byte{1, 1})
		return errSOCKS
	}
	_, err = c.Write([]byte{1, 0})
	return err
}

func (e Exit) request(c net.Conn) (netip.AddrPort, bool, error) {
	var req [22]byte
	if _, err := io.ReadFull(c, req[:4]); err != nil {
		return netip.AddrPort{}, false, err
	}
	dynamic := e.Public && e.Service == (netip.AddrPort{})
	udp := req[1] == 3
	if req[0] != 5 || req[2] != 0 || (req[1] != 1 && !(udp && dynamic)) {
		_ = reply(c, 7)
		return netip.AddrPort{}, false, errSOCKS
	}
	end := 10
	if req[3] == 4 && e.DualStack && e.Public {
		end = 22
	} else if req[3] != 1 {
		_ = reply(c, 8)
		return netip.AddrPort{}, false, errSOCKS
	}
	if _, err := io.ReadFull(c, req[4:end]); err != nil {
		return netip.AddrPort{}, false, err
	}
	ip, ok := netip.AddrFromSlice(req[4 : end-2])
	if !ok || ip.Is4In6() {
		_ = reply(c, 8)
		return netip.AddrPort{}, false, errSOCKS
	}
	dst := netip.AddrPortFrom(ip, binary.BigEndian.Uint16(req[end-2:end]))
	// UDP ASSOCIATE describes a local source. The per-datagram destination
	// is checked separately. A temporary proxy is always fixed, even on v2.
	if !udp && ((!dynamic && dst != e.Service) || e.Public && !e.permittedTCP(dst)) {
		_ = reply(c, 2)
		return netip.AddrPort{}, false, errSOCKS
	}
	return dst, udp, nil
}

func (e Exit) permittedTCP(dst netip.AddrPort) bool {
	allowed, check := policy.PublicAddress, policy.PublicTarget
	if e.DualStack {
		allowed, check = policy.DualAddress, policy.DualTarget
	}
	// The isolated loopback harness maps public addresses to local sockets.
	// A managed public plan cannot contain a loopback endpoint.
	if e.Node.Addr().IsLoopback() {
		return allowed(dst)
	}
	return check(e.Node.Addr(), dst) == nil
}

// ServeSOCKS scopes a validated destination to this connection's Exit copy.
func (e Exit) ServeSOCKS(ctx context.Context, c *net.TCPConn, auth Credentials) (flow.Stats, error) {
	defer c.Close()
	if !auth.valid() || !c.LocalAddr().(*net.TCPAddr).IP.IsLoopback() || !c.RemoteAddr().(*net.TCPAddr).IP.IsLoopback() {
		return flow.Stats{}, errSOCKS
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return flow.Stats{}, err
	}
	if err := authenticate(c, auth); err != nil {
		return flow.Stats{}, err
	}
	dst, udp, err := e.request(c)
	if err != nil {
		return flow.Stats{}, err
	}
	if err := c.SetDeadline(time.Time{}); err != nil {
		return flow.Stats{}, err
	}
	g := e.group
	if g != nil && !g.permits(dst) {
		_ = reply(c, 2)
		return flow.Stats{}, errSOCKS
	}
	order := []int{0}
	if g != nil {
		if g.smart {
			g.refresh(ctx, udp, probeServer)
		}
		order = g.order(udp, time.Now())
	}
	err = ErrRefused
	for _, i := range order {
		if ctx.Err() != nil {
			return flow.Stats{}, ctx.Err()
		}
		x := e
		if g != nil {
			x = g.members[i].exit
			x.Options.Selection = e.Options.Selection
			x.group = g // exclude every gateway address on UDP datagrams
		}
		if !udp && x.Public && !x.permittedTCP(dst) {
			err = errSOCKS
			break
		}
		var stats flow.Stats
		var committed bool
		stats, committed, err = x.attempt(ctx, c, dst, udp, i)
		if committed {
			return stats, err
		}
		// Do not retry a policy denial or explicit destination refusal.
		if errors.Is(err, errSOCKS) || !udp && errors.Is(err, ErrRefused) {
			break
		}
		if g != nil && ctx.Err() == nil {
			g.record(udp, i, false)
		}
	}
	code := byte(1)
	if udp {
		code = 7
	} else if errors.Is(err, ErrRefused) {
		code = 5
	}
	if errors.Is(err, errSOCKS) {
		code = 2
	}
	_ = reply(c, code)
	return flow.Stats{}, err
}

// Only pre-accept failures may try another server. Disarm the setup timer
// before writing even one SOCKS success byte. The application stream and
// its UDP source mapping remain with the winning gateway for their lifetime.
func (e Exit) attempt(parent context.Context, c *net.TCPConn, dst netip.AddrPort, udp bool, index int) (flow.Stats, bool, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var timer *time.Timer
	if e.group != nil {
		timer = time.AfterFunc(2500*time.Millisecond, cancel)
		defer timer.Stop()
		member := e.group.members[index]
		member.active.Add(1)
		defer member.active.Add(-1)
	}
	committed := false
	commit := func() error {
		if timer != nil && !timer.Stop() || ctx.Err() != nil {
			return context.DeadlineExceeded
		}
		committed = true
		if e.group != nil {
			e.group.record(udp, index, true)
		}
		return nil
	}
	if udp {
		err := e.serveUDP(ctx, c, dst, commit)
		return flow.Stats{}, committed, err
	}
	e.Service = dst
	stats, err := e.Bridge(ctx, c, func() error {
		if err := commit(); err != nil {
			return err
		}
		return reply(c, 0)
	})
	return stats, committed, err
}

// DialSOCKS is the synthetic application used by the benchmark. It returns
// the actual TCP socket so the test can exercise CloseWrite and EOF.
func DialSOCKS(ctx context.Context, addr, service netip.AddrPort, auth Credentials) (*net.TCPConn, error) {
	if !auth.valid() || !addr.Addr().IsLoopback() || wire.Target(service) == nil {
		return nil, errSOCKS
	}
	raw, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp4", addr.String())
	if err != nil {
		return nil, err
	}
	c := raw.(*net.TCPConn)
	ok := false
	defer func() {
		if !ok {
			c.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if err = c.SetDeadline(time.Now().Add(12 * time.Second)); err != nil {
		return nil, err
	}
	transact := func(p []byte, n int) ([]byte, error) {
		if _, err := c.Write(p); err != nil {
			return nil, err
		}
		b := make([]byte, n)
		_, err := io.ReadFull(c, b)
		return b, err
	}
	m, err := transact([]byte{5, 1, 2}, 2)
	if err != nil || !bytes.Equal(m, []byte{5, 2}) {
		return nil, errSOCKS
	}
	u := append([]byte{1, byte(len(auth.User))}, auth.User...)
	u = append(u, byte(len(auth.Password)))
	m, err = transact(append(u, auth.Password...), 2)
	if err != nil || !bytes.Equal(m, []byte{1, 0}) {
		return nil, errSOCKS
	}
	atyp := byte(1)
	if service.Addr().Is6() {
		atyp = 4
	}
	m, err = transact(append([]byte{5, 1, 0, atyp}, wire.Target(service)...), 10)
	if err != nil {
		return nil, err
	}
	if m[0] != 5 || m[1] != 0 || m[2] != 0 || m[3] != 1 {
		return nil, ErrRefused
	}
	if err = c.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	ok = true
	return c, nil
}
