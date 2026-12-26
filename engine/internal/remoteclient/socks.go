package remoteclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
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

func authorize(c net.Conn, a Credentials, service netip.AddrPort) error {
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
	if _, err = c.Write([]byte{1, 0}); err != nil {
		return err
	}
	var req [10]byte
	if _, err = io.ReadFull(c, req[:4]); err != nil {
		return err
	}
	if req[0] != 5 || req[2] != 0 || req[1] != 1 {
		_ = reply(c, 7)
		return errSOCKS
	}
	if req[3] != 1 {
		_ = reply(c, 8)
		return errSOCKS
	}
	if _, err = io.ReadFull(c, req[4:]); err != nil {
		return err
	}
	if !bytes.Equal(req[4:], wire.Target(service)) {
		_ = reply(c, 2)
		return errSOCKS
	}
	return nil
}

// ServeSOCKS handles exactly one TCP CONNECT. No DNS, UDP ASSOCIATE,
// fallback or transparent target redirection is supported by the lab.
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
	if err := authorize(c, auth, e.Service); err != nil {
		return flow.Stats{}, err
	}
	if err := c.SetDeadline(time.Time{}); err != nil {
		return flow.Stats{}, err
	}
	accepted := false
	stats, err := e.Bridge(ctx, c, func() error {
		if err := reply(c, 0); err != nil {
			return err
		}
		accepted = true
		return nil
	})
	if err != nil && !accepted {
		code := byte(1)
		if errors.Is(err, ErrRefused) {
			code = 5
		}
		_ = reply(c, code)
	}
	return stats, err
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
	m, err = transact(append([]byte{5, 1, 0, 1}, wire.Target(service)...), 10)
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
