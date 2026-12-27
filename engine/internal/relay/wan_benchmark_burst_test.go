//go:build wanbenchmark

package relay

import (
	"context"
	"encoding/binary"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func TestWANBurstReceipt(t *testing.T) {
	req := wanRequest{'H', 'M', 'U', '4', 0, 48, 255, 255}
	for _, mb := range []byte{8, 32, 48, 64, 96, 128} {
		req[5] = mb
		if req.valid(false) || req.valid(true) != wanBurstSize(int(mb)) {
			t.Fatal("unexpected UDP burst size", mb)
		}
	}
	req[5] = 48
	req[2] = 'W'
	if req.valid(true) {
		t.Fatal("burst download allowed")
	}
	req[2] = 'U'
	req[3] = '3'
	if req.valid(true) {
		t.Fatal("legacy burst allowed")
	}
	req[3] = '4'
	// The final quarter is completely missing. The entire request is
	// still the loss denominator, even if the sender ran longer.
	q := uint32(req.blocks() / 4)
	ack := receiptWAN(req, int(3*q)*wanBlock, time.Second)
	binary.BigEndian.PutUint32(ack[32:], 3*q*wanBlock)
	raw := detailedReceipt(ack, [4]uint32{q, q, q, 0}, time.Millisecond)
	for _, send := range []time.Duration{time.Second / 2, 2 * time.Second} {
		r := wanResult{Group: "wired", Requested: req.blocks() * wanBlock, UnpacedUpload: true, senderElapsed: send, Paths: make(map[string]uint64)}
		if !r.receiveReceipt(req, raw[:]) || r.Loss != 25 || r.Seconds != max(1, send.Seconds()) || r.QuarterPackets[3] != 0 {
			t.Fatal("burst receipt", r)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		u := &wanUDPOrigin{req: req, closed: make(chan struct{}), start: time.Now()}
		defer u.Close()
		u.upload.init(req)
		go func() {
			time.Sleep(2500 * time.Millisecond)
			u.upload.mu.Lock()
			u.upload.last = time.Now()
			u.upload.mu.Unlock()
		}()
		if !u.waitUpload() || time.Since(u.start) != 5500*time.Millisecond {
			t.Fatal("late packets did not extend quiet tail")
		}
	})
}

func TestWANBurstLoopback(t *testing.T) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	allow := []netip.Addr{udpLoop.Addr(), netip.MustParseAddr("127.0.0.2")}
	s, err := listenWANProfileCap(udpLoop, udpNode, node, allow, flow.NewBudget(49<<20), carrier.QUIC, true, 30)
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
	x := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true, Options: flow.Options{Selection: flow.Adaptive, BondingMode: "speed"},
		Sources: []carrier.Source{{IP: allow[0]}, {IP: allow[1]}}, Transports: []string{carrier.QUIC, carrier.QUIC}}
	r := wanTransferProfile(ctx, x, 1, "both", "udp", 48, wanBurstCode, "up", true, "")
	t.Logf("unpaced send=%.4fs receive=%.4fs unique=%d/49152 lost=%.2f%%", r.SenderSeconds, r.ReceiveSeconds, r.Unique, r.Loss)
	if r.Error != "" || !r.UnpacedUpload || r.Offered != 0 || r.SenderSeconds <= 0 || r.Unique == 0 ||
		r.Seconds != max(r.SenderSeconds, r.ReceiveSeconds) || r.Bytes != r.Unique*wanBlock || len(r.QuarterPackets) != 4 {
		t.Fatal("burst accounting", r)
	}
}
