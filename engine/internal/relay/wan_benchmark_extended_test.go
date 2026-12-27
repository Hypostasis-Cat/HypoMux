//go:build wanbenchmark

package relay

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func TestWANExtendedBounds(t *testing.T) {
	req := wanRequest{'H', 'M', 'U', '4', 0, 32, 0, 32}
	for _, size := range []int{32, 48, 64, 96, 128, 160, 192, 224, 256, 288, 320, 384, 448} {
		binary.BigEndian.PutUint16(req[4:], uint16(size))
		if !req.valid(true) || req.blocks()*wanBlock != size<<20 || !wanLongSize(size) {
			t.Fatalf("size %d", size)
		}
		req[3] = '3'
		if req.valid(true) || req.blocks() != 0 {
			t.Fatal("legacy size")
		}
		req[3] = '4'
	}
	req[7] = 12
	if req.valid(true) {
		t.Fatal("overlong UDP transfer allowed")
	}
	req[7] = 0
	if !req.valid(false) || req.valid(true) {
		t.Fatal("wrong mode")
	}
	for _, rate := range []byte{1, 23, 25, 57, 127, 129} {
		req[7] = rate
		if req.valid(true) {
			t.Fatal("unlisted rate")
		}
	}
	req[7] = 32
	size := req.blocks() * wanBlock
	reply := receiptWAN(req, size, 100*time.Second)
	binary.BigEndian.PutUint32(reply[32:], uint32(size))
	q := uint32(req.blocks() / 4)
	msg := detailedReceipt(reply, [4]uint32{q, q, q, q}, 15*time.Millisecond)
	valid := func() bool {
		r := wanResult{Group: "wired", Requested: size, Paths: map[string]uint64{}}
		return r.receiveReceipt(req, msg[:]) && len(r.QuarterPackets) == 4 && r.MaxGapMS == 15
	}
	if !valid() {
		t.Fatal("long receipt rejected")
	}
	msg[43] ^= 1
	if valid() {
		t.Fatal("inconsistent quarter accepted")
	}
	msg[43] ^= 1
	msg[56] ^= 128
	if valid() {
		t.Fatal("negative duration accepted")
	}
}

type wanControlledPath struct {
	net.PacketConn
	tx, rx wanClock
}

func (q *wanControlledPath) ReadFrom(p []byte) (int, net.Addr, error) {
	n, a, err := q.PacketConn.ReadFrom(p)
	q.rx.atRate(n, 10)
	return n, a, err
}
func (q *wanControlledPath) WriteTo(p []byte, addr net.Addr) (int, error) {
	q.tx.atRate(len(p), 10)
	return q.PacketConn.WriteTo(p, addr)
}

func TestWANExtendedLoopback(t *testing.T) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	s, err := listenWANProfile(udpLoop, udpNode, node, []netip.Addr{udpLoop.Addr()}, flow.NewBudget(170<<20), carrier.QUIC, true)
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
	if s.tcp != nil {
		t.Fatal("unwanted TCP listener")
	}
	base := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true, Options: flow.Options{Selection: flow.Adaptive},
		Sources: []carrier.Source{{IP: udpLoop.Addr()}, {IP: udpLoop.Addr()}}, Transports: []string{carrier.QUIC, carrier.QUIC}}
	for _, protocol := range []string{"tcp", "udp"} {
		for _, dir := range []string{"up", "down"} {
			x := base
			x.Options.BondingMode = "speed"
			r := wanTransferProfile(ctx, x, 1, "both", protocol, 32, 64, dir, true, "")
			raw, _ := json.Marshal(r)
			t.Log(string(raw))
			if r.Error != "" || r.Bytes == 0 || r.MaxGapMS <= 0 || protocol == "tcp" && (r.Bytes != 32<<20 || len(r.QuarterMbps) != 4) || protocol == "udp" && len(r.QuarterPackets) != 4 {
				t.Fatal("unexpected long result")
			}
		}
	}
	for _, protocol := range []string{"tcp", "udp"} {
		x := base
		x.Options.BondingMode = "failover"
		if protocol == "tcp" {
			for i := range x.Sources {
				x.Wrap[i] = func(c net.PacketConn) net.PacketConn { return &wanControlledPath{PacketConn: c} }
			}
		}
		r := wanTransferProfile(ctx, x, 1, "both", protocol, 8, 12, "down", true, "wired")
		raw, _ := json.Marshal(r)
		t.Log(string(raw))
		if r.Error != "" || r.Seconds < 3 || r.Fault == nil || r.Fault.DroppedTX+r.Fault.DroppedRX == 0 || r.Fault.OtherRX == 0 || r.Fault.ResumedRX == 0 || r.Paths["wifi"] == 0 {
			t.Fatal("outage did not exercise both paths and recover")
		}
	}
}
