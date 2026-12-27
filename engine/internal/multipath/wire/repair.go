package wire

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"math"
	"math/bits"
	"net/netip"
	"time"
)

const (
	repairFlag  = 0x40 // invalid fragment index for legacy receivers
	repairCount = 8
	repairTag   = 16
	repairSpan  = 50 * time.Millisecond
	repairTTL   = 250 * time.Millisecond
	repairSlots = 16
	seenBlocks  = 16
)

// Group 1..8, 9..16, ... . Leave the group ending in sequence number 0
// unprotected. Ordinary datagrams continue through uint32 wrap as usual.
func repairBase(id uint32) uint32 { return (id-1)&^(repairCount-1) + 1 }

type repairBlock struct {
	base        uint32
	addr        netip.AddrPort
	start       time.Time
	short, long int
	length      uint16
	tag         [repairTag]byte
	xor         [fragmentSize]byte
}

// The tag covers each complete original frame, including sequence, address
// and length. QUIC provides authentication. This additional check rejects
// inconsistent groups even if the missing slot and its size look plausible.
func (b *repairBlock) include(frame, payload []byte) {
	n := len(payload)
	if b.short == 0 || n < b.short {
		b.short = n
	}
	b.long = max(b.long, n)
	b.length ^= uint16(n)
	hash := sha256.Sum256(frame)
	subtle.XORBytes(b.tag[:], b.tag[:], hash[:repairTag])
	subtle.XORBytes(b.xor[:], b.xor[:], payload)
}

func similarSizes(short, long int) bool {
	return short > 0 && long <= fragmentSize && long-short <= max(8, long/8)
}

// RepairEncoder belongs to one direction of one authenticated v3 path
// generation. Its zero value is ready to use.
type RepairEncoder struct {
	repairBlock
	next uint32
}

// Add consumes a normal frame synchronously, retaining no caller buffers.
// Gaps, fragments and address changes disqualify the aligned group.
func (e *RepairEncoder) Add(frame []byte, now time.Time) []byte {
	next := e.next
	e.next = 0
	if len(frame) < fragmentHeader || frame[6] != 0 && frame[6] != fragmentIPv6 {
		return nil
	}
	id, n := be.Uint32(frame), int(be.Uint16(frame[4:]))
	if n < 1 || n > fragmentSize || repairBase(id) > math.MaxUint32-(repairCount-1) {
		return nil
	}
	header := fragmentHeader
	if frame[6] == fragmentIPv6 {
		header += 12
	}
	if len(frame) != header+n {
		return nil
	}
	addr, ok := ParseTarget(frame[7:header])
	if !ok {
		return nil
	}
	if id == repairBase(id) {
		e.repairBlock = repairBlock{base: id, addr: addr, start: now}
	} else if id != next || addr != e.addr || now.Before(e.start) || now.Sub(e.start) > repairSpan {
		return nil
	}
	e.include(frame, frame[header:])
	if id-e.base < repairCount-1 {
		e.next = id + 1
		return nil
	}
	if !similarSizes(e.short, e.long) {
		return nil
	}

	// base, max size, marker, IP version, target, XOR length, tag, XOR payload
	out := make([]byte, 8, header+1+2+repairTag+e.long)
	be.PutUint32(out, e.base)
	be.PutUint16(out[4:], uint16(e.long))
	out[6], out[7] = repairFlag, 4
	if addr.Addr().Is6() {
		out[7] = 6
	}
	out = append(out, frame[7:header]...)
	out = be.AppendUint16(out, e.length)
	out = append(out, e.tag[:]...)
	return append(out, e.xor[:e.long]...)
}

type repairGroup struct {
	repairBlock
	mask       byte
	paritySize int
	closed     bool
}

// RepairReceiver wraps normal reassembly on one v3 path generation.
// Only the XOR accumulators are retained, never eight full payloads per group.
// Duplicate filtering outlives the repair deadline.
type RepairReceiver struct {
	normal DatagramReceiver
	groups [repairSlots]repairGroup
	DatagramWindow
	pending netip.AddrPort
	data    []byte
}

// DatagramWindow is owned by one receiver, or shared under its association
// lock for redundant paths. Only a completed datagram can advance it.
type DatagramWindow struct {
	recent  [seenBlocks]uint64
	newest  uint32
	started bool
}

func (w *DatagramWindow) First(frame []byte) bool {
	if len(frame) < fragmentHeader || frame[6]&repairFlag != 0 {
		return false
	}
	id := be.Uint32(frame)
	if w.seen(id) {
		return false
	}
	w.mark(id)
	return true
}

// Use signed serial distances for uint32 wrap. Retain the current 64-ID
// block and its 15 predecessors. Only delivered messages advance this window.
func (r *DatagramWindow) seen(id uint32) bool {
	ahead := int32((id &^ 63) - (r.newest &^ 63))
	if !r.started || ahead > 0 {
		return false
	}
	return ahead <= -64*seenBlocks || r.recent[(id>>6)%seenBlocks]&(uint64(1)<<(id%64)) != 0
}

func (r *DatagramWindow) mark(id uint32) {
	if !r.started || int32(id-r.newest) > 0 {
		block := id &^ 63
		advance := block - (r.newest &^ 63)
		for n := uint32(0); n < min(advance, 64*seenBlocks); n += 64 {
			r.recent[((block-n)>>6)%seenBlocks] = 0
		}
		r.newest, r.started = id, true
	}
	r.recent[(id>>6)%seenBlocks] |= uint64(1) << (id % 64)
}

// Pending drains the one additional recovered packet, if any. Call once
// after Accept, before passing another frame.
func (r *RepairReceiver) Pending() (netip.AddrPort, []byte, bool) {
	addr, data := r.pending, r.data
	r.pending, r.data = netip.AddrPort{}, nil
	return addr, data, data != nil
}

// Accept immediately releases ordinary datagrams. If an original frame
// completes a repair too, the second result is available from Pending.
func (r *RepairReceiver) Accept(frame []byte, now time.Time) (netip.AddrPort, []byte, bool) {
	r.pending, r.data = netip.AddrPort{}, nil
	if len(frame) < fragmentHeader {
		return netip.AddrPort{}, nil, false
	}
	id := be.Uint32(frame)
	if frame[6] == repairFlag {
		r.parity(frame, id, now)
		return r.Pending()
	}
	if r.seen(id) {
		return netip.AddrPort{}, nil, false
	}
	addr, payload, ok := r.normal.Accept(frame)
	if !ok {
		return netip.AddrPort{}, nil, false
	}
	r.mark(id)
	g := r.group(repairBase(id), addr, now)
	if g != nil {
		if len(payload) == 0 || len(payload) > fragmentSize {
			g.closed = true
		} else {
			g.mask |= 1 << (id - g.base)
			g.include(frame, payload)
			r.try(g)
		}
	}
	return addr, payload, true
}

func (r *RepairReceiver) group(base uint32, addr netip.AddrPort, now time.Time) *repairGroup {
	if base > math.MaxUint32-(repairCount-1) {
		return nil
	}
	// Parity can arrive before the original messages, but it must not
	// advance the replay window or resurrect a much older group.
	if r.started {
		delta := int32(base - repairBase(r.newest))
		if delta <= -repairCount*repairSlots || delta >= repairCount*repairSlots {
			return nil
		}
	}
	g := &r.groups[(base>>3)%repairSlots]
	if g.base != base {
		// A delayed group must never evict a newer group in its slot.
		if g.base != 0 && int32(base-g.base) < 0 && now.Sub(g.start) < repairTTL {
			return nil
		}
		*g = repairGroup{repairBlock: repairBlock{base: base, addr: addr, start: now}}
	}
	if g.closed || now.Before(g.start) || now.Sub(g.start) >= repairTTL || g.addr != addr {
		g.closed = true
		return nil
	}
	return g
}

func (r *RepairReceiver) parity(frame []byte, base uint32, now time.Time) {
	if base != repairBase(base) || base > math.MaxUint32-(repairCount-1) {
		return
	}
	n, end := int(be.Uint16(frame[4:])), 14
	switch frame[7] {
	case 4:
	case 6:
		end += 12
	default:
		return
	}
	if n < 1 || n > fragmentSize || len(frame) != end+2+repairTag+n {
		return
	}
	addr, ok := ParseTarget(frame[8:end])
	if !ok {
		return
	}
	g := r.group(base, addr, now)
	if g == nil || g.paritySize != 0 {
		return
	}
	g.paritySize = n
	g.length ^= be.Uint16(frame[end:])
	tag := frame[end+2 : end+2+repairTag]
	subtle.XORBytes(g.tag[:], g.tag[:], tag)
	subtle.XORBytes(g.xor[:], g.xor[:], frame[end+2+repairTag:])
	r.try(g)
}

func (r *RepairReceiver) try(g *repairGroup) {
	if g.mask == 0xff {
		g.closed = true
		return
	}
	if g.paritySize == 0 || bits.OnesCount8(g.mask) != repairCount-1 {
		return
	}
	g.closed = true
	id := g.base + uint32(bits.TrailingZeros8(^g.mask))
	n := int(g.length)
	if r.seen(id) || max(n, g.long) != g.paritySize || !similarSizes(min(n, g.short), g.paritySize) {
		return
	}
	// All bytes beyond a shorter missing payload must cancel out.
	for _, v := range g.xor[n:g.paritySize] {
		if v != 0 {
			return
		}
	}
	var buf [fragmentHeader + 12 + fragmentSize]byte
	be.PutUint32(buf[:], id)
	be.PutUint16(buf[4:], uint16(n))
	if g.addr.Addr().Is6() {
		buf[6] = fragmentIPv6
	}
	header := 7 + copy(buf[7:], Target(g.addr))
	copy(buf[header:], g.xor[:n])
	hash := sha256.Sum256(buf[:header+n])
	if !bytes.Equal(hash[:repairTag], g.tag[:]) {
		return
	}
	r.mark(id)
	r.pending, r.data = g.addr, bytes.Clone(g.xor[:n])
}
