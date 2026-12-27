package flow

import (
	"math"
	"math/bits"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// A path worker gets an immutable snapshot. Subsequent partial ACKs can
// trim the retained segment without changing the worker's payload or timer.
type transmission struct {
	piece
	writeAt time.Time
}

// Keep the payload until the peer has actually written it to TCP.
// An accepted QUIC write, a later offset, or a lost path is not an ACK.
type segment struct {
	transmission
	attempts int
	extra    bool
	mirrors  uint8 // live slots holding a redundant copy besides path
}

type send struct {
	next, acked, dispatched uint64
	peer                    [wire.MaxPaths]uint64
	fin, closed             bool
	queue                   []*segment
	peak                    uint64
	hole                    bool
}

func (s *send) credit(size int) bool {
	return !s.fin && len(s.queue) < wire.MaxSegments && size > 0 &&
		uint64(size) <= wire.Window-(s.next-s.acked) && s.next <= math.MaxUint64-uint64(size)
}

func (s *send) append(b []byte) error {
	if len(b) > wire.MaxData || !s.credit(len(b)) {
		return wire.ErrProtocol
	}
	p := piece{at: s.next, data: b, path: -1}
	s.queue = append(s.queue, &segment{transmission: transmission{piece: p}})
	s.next += uint64(len(b))
	s.peak = max(s.peak, s.next-s.acked)
	return nil
}

func (s *send) ack(p wire.State) error {
	if p.Committed > s.dispatched || p.GapEnd > s.dispatched {
		return wire.ErrProtocol
	}
	if p.Flags&wire.FinAck != 0 {
		if !s.fin || p.Committed != s.next {
			return wire.ErrProtocol
		}
		s.closed = true
	}
	if p.Committed < s.acked {
		return nil
	}
	for i := range s.peer {
		if p.Delivered[i] < s.peer[i] {
			return wire.ErrProtocol
		}
	}
	s.hole = p.GapEnd > p.Committed
	s.peer = p.Delivered
	s.acked = p.Committed
	for len(s.queue) > 0 && s.queue[0].end() <= s.acked {
		s.queue[0] = nil
		s.queue = s.queue[1:]
	}
	if len(s.queue) > 0 && s.queue[0].at < s.acked {
		h := s.queue[0]
		h.data = h.data[s.acked-h.at:]
		h.at = s.acked
	}
	return nil
}

// A worker may still be sending the old copy. Repairs use the same absolute
// offset and never consume additional logical credit.
func (s *send) lost(index int) {
	for _, h := range s.queue {
		h.mirrors &^= 1 << index
		if h.path == index {
			h.path = -1
			if h.mirrors != 0 {
				// One outstanding copy already covers the retained range.
				// Do not replay it simply because its first path retired.
				h.path = bits.TrailingZeros8(h.mirrors)
				h.mirrors &^= 1 << h.path
			}
		}
	}
}

func (s *send) pending() *segment {
	for _, h := range s.queue {
		if h.path < 0 {
			return h
		}
	}
	return nil
}
