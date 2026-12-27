//go:build wanbenchmark

package relay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func TestWANLargeBounds(t *testing.T) {
	req := wanRequest{'H', 'M', 'U', '3', 0, 0, 0, 12}
	for _, size := range []int{8, 12, 16, 24} {
		binary.BigEndian.PutUint16(req[4:], uint16(size))
		if wanSizeCode(size, 0) != size || !req.valid(true) || req.blocks() != size*1024 {
			t.Fatal("valid size refused", size)
		}
		if d := req.duration(req.blocks()); d > wanLifetime-10*time.Second {
			t.Fatal("UDP cannot finish before deadline", d)
		}
	}
	for _, size := range []int{0, 7, 9, 23, 25, 65535} {
		binary.BigEndian.PutUint16(req[4:], uint16(size))
		if req.valid(true) || wanSizeCode(size, 0) != 0 {
			t.Fatal("invalid size accepted", size)
		}
	}
	for _, rates := range []string{"12", "24", "12,12,12", "24,24,24"} {
		r, ok := wanOfferedRates(rates, true)
		if !ok || r[0] != r[1] || r[1] != r[2] {
			t.Fatal("uniform rates rejected", rates)
		}
	}
	for _, rates := range []string{"1", "12,12,24", "24,12,24", "0", "501"} {
		if _, ok := wanOfferedRates(rates, true); ok {
			t.Fatal("invalid large load", rates)
		}
	}
	binary.BigEndian.PutUint16(req[4:], wanMaxMiB)
	req[7] = 1
	if req.valid(true) {
		t.Fatal("server accepted incompatible rate")
	}
	req[7] = 24
	var rx wanUDPReceive
	rx.init(req)
	var buf [wanBlock]byte
	copy(buf[:], req[:])
	copy(buf[wanUDPHeader:], rx.expected)
	binary.BigEndian.PutUint32(buf[len(req):], uint32(req.blocks()-1))
	if !rx.accept(buf[:]) || !rx.accept(buf[:]) || rx.unique != 1 || rx.duplicates != 1 {
		t.Fatal("last UDP sequence mishandled")
	}
	binary.BigEndian.PutUint32(buf[len(req):], uint32(req.blocks()))
	if rx.accept(buf[:]) {
		t.Fatal("out-of-range sequence accepted")
	}
	req[7] = 0
	if _, err := wanReadTCP(bytes.NewReader(make([]byte, wanChunk)), req, time.Now()); !errors.Is(err, errWANContent) {
		t.Fatal("corrupted chunk accepted")
	}
	if _, err := wanReadTCP(bytes.NewReader([]byte{1}), req, time.Now()); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("truncated chunk accepted")
	}
}

func TestWANLargeLoopback(t *testing.T) {
	client, node := gatewayTestIdentities(t)
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	const total = wanMaxMiB << 20
	budget := flow.NewBudget(4*total + 4096)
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
	exit := remoteclient.Exit{Node: s.Addr(), Identity: client, Public: true, DualStack: true, Options: flow.Options{Selection: flow.Adaptive},
		Sources:    []carrier.Source{{IP: udpLoop.Addr()}, {IP: udpLoop.Addr()}},
		Transports: []string{remoteclient.Split, remoteclient.Split}}
	for _, protocol := range []string{"tcp", "udp"} {
		for _, direction := range []string{"down", "up"} {
			before := budget.Used()
			r := wanTransfer(ctx, exit, 1, "both", protocol, wanMaxMiB, 24, direction)
			used := budget.Used() - before
			t.Logf("budget=%d %+v", used, r)
			if r.Error != "" || r.Requested != total || r.Bytes < total*95/100 || r.Paths["wired"]+r.Paths["wifi"] != uint64(r.Bytes+r.Duplicate*wanBlock) {
				t.Fatal("inconsistent transfer")
			}
			if protocol == "tcp" {
				if r.Bytes != total || len(r.QuarterMbps) != 4 || r.SecondHalfMbps <= 0 {
					t.Fatal("missing TCP windows")
				}
				var seconds float64
				for _, v := range r.QuarterMbps {
					if v <= 0 {
						t.Fatal("invalid TCP window")
					}
					seconds += float64(total/4) * 8 / 1e6 / v
				}
				if diff := seconds - r.Seconds; diff < -0.00001 || diff > 0.00001 {
					t.Fatal("TCP windows disagree", diff)
				}
			} else if r.Unique*wanBlock != r.Bytes || r.Loss != 100*float64(total/wanBlock-r.Unique)/(total/wanBlock) {
				t.Fatal("incorrect UDP counts")
			}
			if direction == "down" {
				if used < total+16 || used > total+48 {
					t.Fatal("wrong download budget", used)
				}
			} else {
				data := uint64(r.Bytes + r.Duplicate*wanBlock)
				if used < data+40 || used > data+200 || (used-data)%40 != 0 {
					t.Fatal("wrong upload budget", used)
				}
			}
		}
	}
}
