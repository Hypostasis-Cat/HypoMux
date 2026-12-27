//go:build wanbenchmark

package relay

import (
	"net"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
)

// The clock starts after both paths are ready. Every subsequent generation
// on the same test slot sees the same outage. No system adapter, route,
// unrelated packet, or other connection is changed.
type wanDisruption struct {
	index                  int
	label                  string
	started                atomic.Pointer[time.Time]
	drops, others, resumed [2]atomic.Uint64
	opened                 atomic.Int32
}

type wanFaultReport struct {
	Path      string `json:"path"`
	DroppedTX uint64 `json:"dropped_tx"`
	DroppedRX uint64 `json:"dropped_rx"`
	OtherTX   uint64 `json:"other_tx_during"`
	OtherRX   uint64 `json:"other_rx_during"`
	ResumedTX uint64 `json:"resumed_tx"`
	ResumedRX uint64 `json:"resumed_rx"`
	Sockets   int32  `json:"socket_attempts"`
}

func (d *wanDisruption) begin() {
	if d != nil {
		now := time.Now()
		d.started.Store(&now)
	}
}
func (d *wanDisruption) report() *wanFaultReport {
	return &wanFaultReport{Path: d.label, DroppedTX: d.drops[0].Load(), DroppedRX: d.drops[1].Load(),
		OtherTX: d.others[0].Load(), OtherRX: d.others[1].Load(), ResumedTX: d.resumed[0].Load(), ResumedRX: d.resumed[1].Load(), Sockets: d.opened.Load()}
}

func (d *wanDisruption) wrapper(slot int, inner carrier.WrapSocket) carrier.WrapSocket {
	return func(sock net.PacketConn) net.PacketConn {
		if inner != nil {
			sock = inner(sock)
		}
		if slot == d.index {
			d.opened.Add(1)
		}
		return &wanSocket{PacketConn: sock, slot: slot, d: d}
	}
}

func (d *wanDisruption) drop(slot, direction int) bool {
	t := d.started.Load()
	if t == nil {
		return false
	}
	elapsed := time.Since(*t)
	switch {
	case elapsed < time.Second:
	case elapsed < 3*time.Second:
		if slot == d.index {
			d.drops[direction].Add(1)
			return true
		}
		d.others[direction].Add(1)
	case slot == d.index:
		d.resumed[direction].Add(1)
	}
	return false
}

type wanSocket struct {
	net.PacketConn
	slot int
	d    *wanDisruption
}

func (s *wanSocket) ReadFrom(buf []byte) (int, net.Addr, error) {
	for {
		n, a, err := s.PacketConn.ReadFrom(buf)
		if err != nil || !s.d.drop(s.slot, 1) {
			return n, a, err
		}
	}
}

func (s *wanSocket) WriteTo(buf []byte, addr net.Addr) (int, error) {
	if s.d.drop(s.slot, 0) {
		return len(buf), nil
	}
	return s.PacketConn.WriteTo(buf, addr)
}

func (s *wanSocket) SetReadBuffer(n int) error {
	if sock, ok := s.PacketConn.(interface{ SetReadBuffer(int) error }); ok {
		return sock.SetReadBuffer(n)
	}
	return nil
}
func (s *wanSocket) SetWriteBuffer(n int) error {
	if sock, ok := s.PacketConn.(interface{ SetWriteBuffer(int) error }); ok {
		return sock.SetWriteBuffer(n)
	}
	return nil
}
