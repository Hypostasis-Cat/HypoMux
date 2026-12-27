package wire

import (
	"net/netip"
	"time"
)

// The SOCKS5 IPv4 (10) or IPv6 (22) header must fit on IPv4 loopback.
// 1024 leaves room for QUIC overhead even at its minimum 1200-byte MTU.
const (
	MaxUDP         = 65507 - 10
	MaxUDP6        = 65507 - 22
	fragmentSize   = 1024
	fragmentHeader = 13
	fragmentIPv6   = 0x80 // flags in the high bits of the fragment index
)

// Each direction of a dedicated QUIC connection has its own sequence space.
// Writes never wait for another packet to be acknowledged or retransmitted.
type DatagramSender struct{ seq uint32 }

func (s *DatagramSender) Send(addr netip.AddrPort, data []byte, send func([]byte) error) error {
	s.seq++
	return SendDatagram(s.seq, addr, data, send)
}

// SendDatagram uses an association sequence in redundant mode. Each copy
// carries the same ID on every fragment, including across path rejoins.
func SendDatagram(id uint32, addr netip.AddrPort, data []byte, send func([]byte) error) error {
	target := Target(addr)
	if target == nil || len(data) > MaxUDP || addr.Addr().Is6() && len(data) > MaxUDP6 {
		return ErrProtocol
	}
	var b [fragmentHeader + 12 + fragmentSize]byte
	be.PutUint32(b[:], id)
	be.PutUint16(b[4:], uint16(len(data)))
	if addr.Addr().Is6() {
		b[6] = fragmentIPv6
	}
	header := 7 + copy(b[7:], target)
	for {
		n := copy(b[header:header+fragmentSize], data)
		if err := send(b[:header+n]); err != nil {
			return err
		}
		data = data[n:]
		if len(data) == 0 {
			return nil
		}
		b[6]++
	}
}

type partial struct {
	id    uint32
	addr  netip.AddrPort
	until time.Time
	mask  uint64
	data  []byte
}

// A receiver belongs to a single direction and association. Limit incomplete
// messages to eight (under 512 KiB total). Never queue small packets behind a
// missing fragment. QUIC already discards replayed transport packets.
type DatagramReceiver struct{ slots [8]partial }

func (r *DatagramReceiver) Accept(b []byte) (netip.AddrPort, []byte, bool) {
	if len(b) < fragmentHeader {
		return netip.AddrPort{}, nil, false
	}
	id, total, index := be.Uint32(b), int(be.Uint16(b[4:])), int(b[6])
	header, limit := fragmentHeader, MaxUDP
	if index&fragmentIPv6 != 0 {
		header, limit = header+12, MaxUDP6
		index &^= fragmentIPv6
	}
	if len(b) < header || index >= 64 || total > limit {
		return netip.AddrPort{}, nil, false
	}
	addr, ok := ParseTarget(b[7:header])
	if !ok {
		return netip.AddrPort{}, nil, false
	}
	data := b[header:]
	offset := index * fragmentSize
	if (index > 0 && offset >= total) ||
		len(data) != min(fragmentSize, total-offset) {
		return netip.AddrPort{}, nil, false
	}
	if total <= fragmentSize {
		return addr, data, true
	}
	p := &r.slots[id%uint32(len(r.slots))]
	now := time.Now()
	if p.data == nil || p.id != id {
		*p = partial{id: id, addr: addr, until: now.Add(2 * time.Second), data: make([]byte, total)}
	}
	if now.After(p.until) || p.addr != addr || len(p.data) != total || p.mask&(1<<index) != 0 {
		return netip.AddrPort{}, nil, false
	}
	copy(p.data[offset:], data)
	p.mask |= 1 << index
	count := (total + fragmentSize - 1) / fragmentSize
	if p.mask != uint64(1)<<count-1 {
		return netip.AddrPort{}, nil, false
	}
	payload := p.data
	*p = partial{}
	return addr, payload, true
}
