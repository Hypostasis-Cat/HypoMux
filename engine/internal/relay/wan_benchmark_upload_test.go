//go:build wanbenchmark

package relay

import (
	"bytes"
	"context"
	"crypto/sha3"
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// The 16-byte test marker and nonce are part of the measured payload, as is
// each UDP sequence number. Only the return receipt is outside the upload.
// Echoing the exact request in the paired channel binds it to this run.
type wanReceipt [40]byte

// Keep the original 40-byte receipt for all v3 callers. Only an extended
// request can receive the four unique counts and the receive gap in ns.
type wanDetailedReceipt [64]byte

func (r wanRequest) receiptSize() int {
	if r.extended() {
		return len(wanDetailedReceipt{})
	}
	return len(wanReceipt{})
}

func detailedReceipt(base wanReceipt, quarters [4]uint32, gap time.Duration) wanDetailedReceipt {
	var out wanDetailedReceipt
	copy(out[:], base[:])
	for i, n := range quarters {
		binary.BigEndian.PutUint32(out[40+4*i:], n)
	}
	binary.BigEndian.PutUint64(out[56:], uint64(gap))
	return out
}

func (r *wanResult) receiveReceipt(req wanRequest, raw []byte) bool {
	if len(raw) != req.receiptSize() || !r.applyReceipt(req, wanReceipt(raw)) {
		return false
	}
	if !req.extended() {
		return true
	}
	gap := time.Duration(binary.BigEndian.Uint64(raw[56:]))
	if gap < 0 || gap > time.Duration(binary.BigEndian.Uint64(raw[20:])) {
		return false
	}
	r.MaxGapMS = gap.Seconds() * 1000
	var total int
	for i := range 4 {
		n := int(binary.BigEndian.Uint32(raw[40+4*i:]))
		if n > req.blocks()/4 {
			return false
		}
		total += n
		if req.rate() != 0 {
			r.QuarterPackets = append(r.QuarterPackets, n)
		}
	}
	return total == r.Unique
}

func receiptWAN(req wanRequest, n int, elapsed time.Duration) wanReceipt {
	var a wanReceipt
	copy(a[:], req[:])
	binary.BigEndian.PutUint32(a[16:], uint32(n))
	binary.BigEndian.PutUint64(a[20:], uint64(elapsed))
	return a
}

func (r *wanResult) applyReceipt(req wanRequest, a wanReceipt) bool {
	n := int(binary.BigEndian.Uint32(a[16:]))
	elapsed := time.Duration(binary.BigEndian.Uint64(a[20:]))
	if wanRequest(a[:]) != req || n <= 0 || n > r.Requested || elapsed < 0 || elapsed > wanLimit(req.extended()) {
		return false
	}
	r.ReceiveSeconds = elapsed.Seconds()
	if req.rate() == 0 {
		if n != r.Requested || elapsed == 0 {
			return false
		}
		var boundaries [3]time.Duration
		for i := range boundaries {
			boundaries[i] = time.Duration(binary.BigEndian.Uint32(a[28+4*i:])) * time.Microsecond
		}
		r.tcpWindows(boundaries, elapsed)
	} else {
		if n%wanBlock != 0 {
			return false
		}
		// Expose both raw first-to-last packet time and effective duration
		// so loss at either edge does not inflate the reported goodput.
		if req.burst() {
			if !r.UnpacedUpload || r.senderElapsed <= 0 || r.senderElapsed > wanLongLifetime {
				return false
			}
			elapsed = max(r.senderElapsed, elapsed)
		} else {
			elapsed = max(req.duration(req.blocks()), elapsed+req.duration(1))
		}
		r.Unique = n / wanBlock
		r.Duplicate = int(binary.BigEndian.Uint32(a[28:]))
		r.Loss = float64(req.blocks()-r.Unique) * 100 / float64(req.blocks())
		labels := []string{r.Group}
		if r.Group == "both" {
			labels = []string{"wired", "wifi"}
		}
		var total uint64
		for i, k := range labels {
			v := uint64(binary.BigEndian.Uint32(a[32+4*i:]))
			if v%wanBlock != 0 {
				return false
			}
			r.Paths[k] = v
			total += v
		}
		if total != uint64(n)+uint64(r.Duplicate)*wanBlock {
			return false
		}
	}
	r.Bytes = n
	r.measure(elapsed)
	return true
}

func wanReceiveTCP(c *net.TCPConn, req wanRequest) {
	// Verify each chunk while receiving. Exclude FIN and receipt latency.
	sample, err := wanReadTCP(c, req, time.Now())
	if err != nil {
		return
	}
	var extra [1]byte
	if n, err := c.Read(extra[:]); n != 0 || err != io.EOF {
		return
	}
	ack := receiptWAN(req, sample.count, sample.elapsed)
	// TCP reuses the three 32-bit words reserved for UDP accounting.
	// Cumulative microseconds comfortably cover the 90-second hard limit.
	if sample.count >= 8<<20 {
		for i, v := range sample.boundaries {
			binary.BigEndian.PutUint32(ack[28+4*i:], uint32(v.Microseconds()))
		}
	}
	full := detailedReceipt(ack, [4]uint32{}, sample.gap)
	if _, err := c.Write(full[:req.receiptSize()]); err == nil {
		c.CloseWrite()
	}
}

func (r *wanResult) uploadTCP(c *net.TCPConn, req wanRequest) string {
	start := time.Now()
	if err := wanSendTCP(c, req); err != nil || c.CloseWrite() != nil {
		return "tcp_upload"
	}
	var ack wanDetailedReceipt
	if _, err := io.ReadFull(c, ack[:req.receiptSize()]); err != nil {
		return "tcp_receipt_missing"
	}
	r.confirmed = time.Since(start)
	var extra [1]byte
	if n, err := c.Read(extra[:]); n != 0 || err != io.EOF || !r.receiveReceipt(req, ack[:req.receiptSize()]) {
		return "tcp_receipt_invalid"
	}
	return ""
}

const wanUDPHeader = len(wanRequest{}) + 4

func (r *wanResult) uploadUDP(ctx context.Context, sock *net.UDPConn, req wanRequest) string {
	// The ordinary runs pace one application socket across all paths.
	// Burst runs only wait on the socket. Neither mode retries a packet.
	msg := udpRequest(wanLabel, make([]byte, wanBlock))
	const header = 10
	copy(msg[header:], req[:])
	copy(msg[header+wanUDPHeader:], sha3.SumSHAKE256(req[:], wanBlock-wanUDPHeader))
	d, _ := ctx.Deadline()
	sock.SetWriteDeadline(d)
	blocks, burst := req.blocks(), req.burst()
	start := time.Now()
	for seq := range blocks {
		if !burst {
			time.Sleep(time.Until(start.Add(req.duration(seq))))
		}
		binary.BigEndian.PutUint32(msg[header+len(req):], uint32(seq))
		if seq == 0 && burst {
			start = time.Now()
		}
		if n, err := sock.Write(msg); err != nil || n != len(msg) {
			return "udp_upload"
		}
	}
	if burst {
		r.senderElapsed = time.Since(start)
		r.SenderSeconds = r.senderElapsed.Seconds()
	}
	// Allow for pacing and reordering on the slower link. A lost receipt
	// is a failed measurement, never a successful upload of locally sent data.
	wait := 9 * time.Second
	if burst {
		wait = 12 * time.Second
	}
	sock.SetReadDeadline(minTimeWAN(d, time.Now().Add(wait)))
	var b [header + len(wanDetailedReceipt{}) + 1]byte
	n, err := sock.Read(b[:])
	if err != nil {
		return "udp_receipt_missing"
	}
	if n != header+req.receiptSize() || !bytes.Equal(msg[:header], b[:header]) || !r.receiveReceipt(req, b[header:n]) {
		return "udp_receipt_invalid"
	}
	return ""
}

type wanUDPReceive struct {
	quarters           [4]uint32
	gap                time.Duration
	frozen             wanDetailedReceipt
	mu                 sync.Mutex
	expected           []byte
	seen               []bool
	unique, duplicates int
	first, last        time.Time
	complete           chan struct{}
	receipt            wanReceipt
	replies            int
}

func (u *wanUDPReceive) init(req wanRequest) {
	u.expected = sha3.SumSHAKE256(req[:], wanBlock-wanUDPHeader)
	u.seen = make([]bool, req.blocks())
	u.complete = make(chan struct{})
}

func (u *wanUDPReceive) accept(b []byte) bool {
	seq := binary.BigEndian.Uint32(b[len(wanRequest{}):])
	if seq >= uint32(len(u.seen)) || !bytes.Equal(b[wanUDPHeader:], u.expected) {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.seen[seq] {
		u.duplicates++
		return true
	}
	u.seen[seq] = true
	now := time.Now()
	if !u.last.IsZero() {
		u.gap = max(u.gap, now.Sub(u.last))
	}
	u.last = now
	u.quarters[int(seq)*4/len(u.seen)]++
	if u.unique == 0 {
		u.first = u.last
	}
	u.unique++
	if u.unique == len(u.seen) {
		close(u.complete)
	}
	return true
}

// Read the per-path counters at the receiving gateway. Copy the candidate
// list before taking writeMu, respecting the production lock order. The
// write lock covers both WriteTo and recording its packet in the bond.
func (u *wanUDPOrigin) snapshot() bool {
	s := u.server
	s.mu.Lock()
	var bonds []*udpBond
	for _, b := range s.bonds {
		bonds = append(bonds, b)
	}
	s.mu.Unlock()
	for _, b := range bonds {
		b.writeMu.Lock()
		if b.sock != u {
			b.writeMu.Unlock()
			continue
		}
		defer b.writeMu.Unlock()
		b.mu.Lock()
		defer b.mu.Unlock()
		rx := &u.upload
		rx.mu.Lock()
		defer rx.mu.Unlock()
		if rx.unique == 0 || len(b.stats.Paths) > 2 || b.stats.Received != uint64((rx.unique+rx.duplicates)*wanBlock) {
			return false
		}
		rx.receipt = receiptWAN(u.req, rx.unique*wanBlock, rx.last.Sub(rx.first))
		binary.BigEndian.PutUint32(rx.receipt[28:], uint32(rx.duplicates))
		for i, p := range b.stats.Paths {
			binary.BigEndian.PutUint32(rx.receipt[32+4*i:], uint32(p.Received))
		}
		rx.frozen = detailedReceipt(rx.receipt, rx.quarters, rx.gap)
		return true
	}
	return false
}

func TestWANUploadReceipts(t *testing.T) {
	req := wanRequest{'H', 'M', 'U', '3', 0, 1, 0, 10}
	u := &wanUDPOrigin{req: req, closed: make(chan struct{})}
	u.upload.init(req)
	defer u.Close()
	msg := make([]byte, wanBlock)
	copy(msg, req[:])
	copy(msg[wanUDPHeader:], u.upload.expected)
	for _, seq := range []uint32{8, 1, 8, 0} {
		binary.BigEndian.PutUint32(msg[len(req):], seq)
		if !u.upload.accept(msg) {
			t.Fatal("valid packet rejected")
		}
	}
	msg[wanBlock-1] ^= 1
	if u.upload.accept(msg) {
		t.Fatal("corrupted payload accepted")
	}
	b := &udpBond{}
	b.sock = u
	b.stats = flow.Stats{Received: 4 * wanBlock, Paths: []flow.PathStats{{Received: 3 * wanBlock}, {Received: wanBlock}}}
	u.server = &Server{bonds: map[wire.Ticket]*udpBond{{}: b}}
	if !u.snapshot() {
		t.Fatal("no receipt for valid upload")
	}
	r := wanResult{Group: "both", Requested: req.blocks() * wanBlock, Paths: map[string]uint64{}}
	if !r.applyReceipt(req, u.upload.receipt) || r.Bytes != 3*wanBlock || r.Unique != 3 || r.Duplicate != 1 || r.Loss != 100.0*1021/1024 || r.Paths["wifi"] != wanBlock {
		t.Fatal("incorrect packet accounting", r)
	}
	// The first receipt may have been lost. Repeating the receipt cannot
	// change the original measurement, even if a late packet appears.
	u.upload.replies = 1
	var repeated wanReceipt
	if n, _, err := u.replyUDP(repeated[:]); n != len(repeated) || err != nil || repeated != u.upload.receipt {
		t.Fatal("receipt retry")
	}
	repeated[8] ^= 1
	if r.applyReceipt(req, repeated) {
		t.Fatal("foreign receipt accepted")
	}
	repeated = u.upload.receipt
	repeated[39] ^= 1
	if r.applyReceipt(req, repeated) {
		t.Fatal("broken path total accepted")
	}
	req[7] = 0
	if r.applyReceipt(req, receiptWAN(req, r.Requested-1, time.Second)) {
		t.Fatal("short TCP upload accepted")
	}
}

func (u *wanUDPOrigin) waitUpload() bool {
	rx := &u.upload
	if !u.req.burst() {
		select {
		case <-u.closed:
			return false
		case <-rx.complete:
		case <-time.After(u.req.duration(u.req.blocks()) + 2*time.Second):
		}
		return true
	}
	// The last sequence can be lost. Wait for three seconds without
	// new unique packets, extending the deadline for late arrivals.
	// Keep that quiet tail out of both sender and receiver timing.
	for {
		rx.mu.Lock()
		last := rx.last
		rx.mu.Unlock()
		if last.IsZero() {
			last = u.start
		}
		remaining := time.Until(last.Add(3 * time.Second))
		if remaining <= 0 {
			return true
		}
		select {
		case <-u.closed:
			return false
		case <-rx.complete:
			return true
		case <-time.After(remaining):
		}
	}
}

func (u *wanUDPOrigin) replyUDP(buf []byte) (int, net.Addr, error) {
	rx := &u.upload
	switch {
	case rx.replies == 0:
		if !u.waitUpload() || !u.snapshot() {
			return 0, nil, net.ErrClosed
		}
	case rx.replies < 5:
		select {
		case <-u.closed:
			return 0, nil, net.ErrClosed
		case <-time.After(250 * time.Millisecond):
		}
	default:
		<-u.closed
		return 0, nil, net.ErrClosed
	}
	rx.replies++
	return copy(buf, rx.frozen[:u.req.receiptSize()]), net.UDPAddrFromAddrPort(wanLabel), nil
}
