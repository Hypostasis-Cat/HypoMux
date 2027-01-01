package services

import (
	"context"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/protocol/socks/socks5"
)

func (h *liveProxies) forward(c net.Conn) {
	defer c.Close()
	stop := context.AfterFunc(h.ctx, func() { c.Close() })
	defer stop()
	slot, req, err := upstreamHandshake(c, h.password)
	if err != nil {
		return
	}
	p, ok := h.current.Load().clients[slot]
	if !ok {
		rejectUpstream(c)
		return
	}
	ctx, cancel := context.WithTimeout(h.ctx, 12*time.Second)
	defer cancel()
	switch req.Command {
	case socks5.CommandConnect:
		if !req.Destination.IsValid() || req.Destination.Port == 0 {
			rejectUpstream(c)
			return
		}
		remote, err := p.connect(ctx, req.Destination)
		if err != nil {
			rejectUpstream(c)
			return
		}
		defer remote.Close()
		defer h.trackProxyLeg(slot, remote)()
		if socks5.WriteResponse(c, socks5.Response{}) != nil {
			return
		}
		c.SetDeadline(time.Time{})
		relayProxyTCP(h.ctx, c, remote)
	case socks5.CommandUDPAssociate:
		control, remote, err := p.associate(ctx)
		if err != nil {
			rejectUpstream(c)
			return
		}
		defer control.Close()
		defer remote.Close()
		defer h.trackProxyLeg(slot, control)()
		defer h.trackProxyLeg(slot, remote)()
		relayProxyUDP(h.ctx, c, control, remote)
	default:
		rejectUpstream(c)
	}
}

func rejectUpstream(c net.Conn) {
	_ = socks5.WriteResponse(c, socks5.Response{ReplyCode: socks5.ReplyCodeFailure})
}

func relayProxyTCP(ctx context.Context, c, remote net.Conn) {
	closeBoth := func() { c.Close(); remote.Close() }
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	var wg sync.WaitGroup
	copyHalf := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if half, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
			_ = half.CloseWrite()
		} else {
			closeBoth()
		}
	}
	wg.Go(func() { copyHalf(remote, c) })
	copyHalf(c, remote)
	wg.Wait()
}

// The local TUN and the upstream both speak RFC 1928. Forward each
// datagram with its original header intact and keep both control sockets
// open. Restrict the loopback relay to the first source port.
func relayProxyUDP(ctx context.Context, c, control, remote net.Conn) {
	relay, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		rejectUpstream(c)
		return
	}
	defer relay.Close()
	if socks5.WriteResponse(c, socks5.Response{Bind: M.SocksaddrFromNet(relay.LocalAddr()).Unwrap()}) != nil {
		return
	}
	c.SetDeadline(time.Time{})
	var once sync.Once
	closeAll := func() {
		once.Do(func() { relay.Close(); remote.Close(); control.Close(); c.Close() })
	}
	stop := context.AfterFunc(ctx, closeAll)
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	defer closeAll()
	for _, ctrl := range []net.Conn{c, control} {
		wg.Go(func() { var b [1]byte; _, _ = ctrl.Read(b[:]); closeAll() })
	}
	var peer netip.AddrPort
	buf := make([]byte, 65535)
	for {
		relay.SetReadDeadline(time.Now().Add(5 * time.Minute))
		n, from, err := relay.ReadFromUDPAddrPort(buf)
		if err != nil {
			return
		}
		if !from.Addr().IsLoopback() || n < 7 || buf[0] != 0 || buf[1] != 0 || buf[2] != 0 {
			continue
		}
		if !peer.IsValid() {
			peer = from
			wg.Go(func() {
				defer closeAll()
				b := make([]byte, 65535)
				for {
					size, err := remote.Read(b)
					if err != nil {
						return
					}
					if size < 7 || b[0] != 0 || b[1] != 0 || b[2] != 0 {
						continue
					}
					if _, err = relay.WriteToUDPAddrPort(b[:size], peer); err != nil {
						return
					}
				}
			})
		}
		if peer != from {
			continue
		}
		if _, err = remote.Write(buf[:n]); err != nil {
			return
		}
	}
}
