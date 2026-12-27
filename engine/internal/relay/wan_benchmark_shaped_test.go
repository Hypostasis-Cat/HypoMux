//go:build wanbenchmark

package relay

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Local test only. Each path has independent up and down clocks. Charge every
// TLS stream byte and QUIC UDP payload byte (including handshakes and ACKs).
// Kernel TCP/IP headers and the outer UDP/IP headers are outside the model.
const (
	wanCapMbps     = 16
	wanOfferedMbps = 24 // fixed across all groups, below twice the path cap
	wanTestMiB     = 2
)

type wanClock struct {
	mu   sync.Mutex
	next time.Time
}

func (p *wanClock) pace(n int) {
	p.atRate(n, wanCapMbps)
}

func (p *wanClock) atRate(n, mbps int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Bound idle credit to 1 ms to absorb timer jitter without banking bursts.
	if floor := time.Now().Add(-time.Millisecond); p.next.Before(floor) {
		p.next = floor
	}
	p.next = p.next.Add(time.Duration(n) * 8 * time.Microsecond / time.Duration(mbps))
	time.Sleep(time.Until(p.next))
}

// Hide batch/GSO methods so every encrypted packet goes through the clock.
// Bound inbound buffering. Outbound backpressure reaches the real bounded
// QUIC DATAGRAM queues, which can drop packets under sustained overload.
type wanShapedUDP struct {
	net.PacketConn
	up, down wanClock
}

func (q *wanShapedUDP) SetReadBuffer(n int) error {
	return q.PacketConn.(*net.UDPConn).SetReadBuffer(min(n, 64<<10))
}
func (q *wanShapedUDP) SetWriteBuffer(n int) error {
	return q.PacketConn.(*net.UDPConn).SetWriteBuffer(n)
}
func (q *wanShapedUDP) ReadFrom(p []byte) (int, net.Addr, error) {
	n, a, err := q.PacketConn.ReadFrom(p)
	q.down.pace(n)
	return n, a, err
}

func (q *wanShapedUDP) WriteTo(p []byte, addr net.Addr) (int, error) {
	q.up.pace(len(p))
	return q.PacketConn.WriteTo(p, addr)
}

func wanCopyTLS(dst, src *net.TCPConn, mbps int) {
	defer dst.CloseWrite()
	var p wanClock
	var b [8192]byte
	for {
		n, err := src.Read(b[:])
		if n > 0 {
			p.atRate(n, mbps)
			if _, err := dst.Write(b[:n]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// Split TCP has no socket wrapper. Bridge only to this test's loopback
// listener, below the paired TLS layer. A fresh clock belongs to each path.
func wanTCPShaper(t *testing.T, ctx context.Context, server netip.AddrPort, connections *atomic.Int32, mbps int) netip.AddrPort {
	t.Helper()
	if server.Addr() != udpLoop.Addr() {
		t.Fatal("expected loopback node")
	}
	l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(udpLoop))
	if err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			c, err := l.AcceptTCP()
			if err != nil {
				return
			}
			connections.Add(1)
			workers.Go(func() {
				defer c.Close()
				upstream, err := net.DialTCP("tcp4", nil, net.TCPAddrFromAddrPort(server))
				if err != nil {
					return
				}
				defer upstream.Close()
				stop := context.AfterFunc(ctx, func() { c.Close(); upstream.Close() })
				defer stop()
				var halves sync.WaitGroup
				halves.Go(func() { wanCopyTLS(upstream, c, mbps) })
				wanCopyTLS(c, upstream, mbps)
				halves.Wait()
			})
		}
	})
	t.Cleanup(func() { l.Close(); workers.Wait() })
	return l.Addr().(*net.TCPAddr).AddrPort()
}

func TestWANShapedLoopback(t *testing.T) {
	// Fresh gateway, time limit, connection counts and budget per direction.
	for _, direction := range []string{"down", "up"} {
		t.Run(direction, func(t *testing.T) { wanShapedDirection(t, direction) })
	}
}

func wanShapedDirection(t *testing.T, direction string) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	budget := flow.NewBudget(16 << 20)
	s, err := newWANServer(udpLoop, udpNode, node, []netip.Addr{udpLoop.Addr()}, budget)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	var connections atomic.Int32
	tcp := wanTCPShaper(t, ctx, s.Addr(), &connections, wanCapMbps)
	t.Logf("loopback transport cap %d Mbps/path, fixed UDP offer %d Mbps, %d MiB per single application flow", wanCapMbps, wanOfferedMbps, wanTestMiB)
	for _, protocol := range []string{"tcp", "udp"} {
		var rates [3]float64
		for g, group := range []string{"wired", "wifi", "both"} {
			before := connections.Load()
			exit := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true, Options: flow.Options{Selection: flow.Adaptive}}
			if protocol == "tcp" {
				exit.Node = tcp
			}
			for _, slot := range []string{"wired", "wifi"} {
				if slot != group && group != "both" {
					continue
				}
				exit.Wrap[len(exit.Sources)] = func(pc net.PacketConn) net.PacketConn {
					connections.Add(1)
					return &wanShapedUDP{PacketConn: pc}
				}
				exit.Sources = append(exit.Sources, carrier.Source{IP: udpLoop.Addr()})
				exit.Transports = append(exit.Transports, remoteclient.Split)
			}
			meter := budget.Used()
			r := wanTransfer(ctx, exit, 1, group, protocol, wanTestMiB, wanOfferedMbps, direction)
			used := budget.Used() - meter
			// The receiver's first read can contain an entire TLS chunk.
			// For a capped local comparison include the first write through
			// receipt, retaining the raw server interval in receiver_seconds.
			if direction == "up" && protocol == "tcp" && r.Error == "" {
				if r.confirmed.Seconds() < r.ReceiveSeconds {
					t.Error("missing TCP confirmation")
				}
				r.measure(r.confirmed)
			}
			data, _ := json.Marshal(r)
			t.Log(string(data))
			if r.Error != "" || r.Bytes == 0 || r.Direction != direction || r.Requested != wanTestMiB<<20 || int(connections.Load()-before) != len(exit.Sources) {
				t.Errorf("failed transfer or extra transport connections in %s/%s/%s", direction, protocol, group)
			}
			if direction == "up" {
				// The gateway charges only delivered application bytes and
				// the receipt(s), not the full load offered by the sender.
				dataBytes := uint64(r.Bytes + r.Duplicate*wanBlock)
				unit := uint64(len(wanReceipt{}))
				maxReplies := uint64(1)
				if protocol == "udp" {
					maxReplies = 5
				}
				if used < dataBytes+unit || used > dataBytes+maxReplies*unit || (used-dataBytes)%unit != 0 || r.ReceiveSeconds <= 0 {
					t.Errorf("%s/%s: upload receipt disagrees with gateway usage (received %d, used %d)", protocol, group, dataBytes, used)
				}
			}
			rates[g] = r.Mbps
		}
		t.Logf("%s %s ratio over faster single %.3f", direction, protocol, rates[2]/max(rates[0], rates[1]))
	}
}

// Keep both writers busy past a full adaptive calibration and review
// cycle even on fast builders. Charge TLS bytes, not just user payload.
func TestWANSustainedTCP(t *testing.T) {
	if testing.Short() {
		t.Skip("two long local transfers")
	}
	const mbps = 4
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 160*time.Second)
	defer cancel()
	s, err := newWANServer(udpLoop, udpNode, node, []netip.Addr{udpLoop.Addr()}, flow.NewBudget(49<<20))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	var connections atomic.Int32
	tcp := wanTCPShaper(t, ctx, s.Addr(), &connections, mbps)
	for _, direction := range []string{"down", "up"} {
		exit := remoteclient.Exit{
			Node: tcp, Identity: client, Public: true, DualStack: true, Options: flow.Options{Selection: flow.Adaptive},
			Sources:    []carrier.Source{{IP: udpLoop.Addr()}, {IP: udpLoop.Addr()}},
			Transports: []string{remoteclient.Split, remoteclient.Split},
		}
		before := connections.Load()
		r := wanTransfer(ctx, exit, 1, "both", "tcp", 24, 0, direction)
		data, _ := json.Marshal(r)
		t.Logf("%d Mbps per TLS path %s", mbps, data)
		if r.Error != "" || r.Bytes != 24<<20 || connections.Load()-before != 2 || r.SecondHalfMbps <= mbps || r.Seconds < 24 {
			t.Errorf("expected continuing joint delivery in %s", direction)
		}
	}
}
