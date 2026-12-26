// Package flow joins independent authenticated paths to one duplex TCP socket.
package flow

import (
	"bytes"
	"math"
	"sort"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

type piece struct {
	at   uint64
	data []byte
	path int
}

func (p piece) end() uint64 { return p.at + uint64(len(p.data)) }

// receive is owned by one event loop. While the first chunk is being
// written, it is still present here, so overlapping repairs are checked.
type receive struct {
	committed                  uint64
	delivered                  [wire.MaxPaths]uint64
	final                      uint64
	fin, closed                bool
	chunks                     []piece // sorted, disjoint, retain the original path attribution
	buffered, peak, duplicates uint64
}

func (r *receive) finish(offset uint64) error {
	if r.fin && r.final != offset || offset < r.committed || offset-r.committed > wire.Window ||
		len(r.chunks) > 0 && r.chunks[len(r.chunks)-1].end() > offset {
		return wire.ErrProtocol
	}
	r.fin, r.final = true, offset
	return nil
}

func (r *receive) add(p piece) error {
	if p.at > math.MaxUint64-uint64(len(p.data)) || len(p.data) == 0 || len(p.data) > wire.MaxData ||
		p.path < 0 || p.path >= wire.MaxPaths {
		return wire.ErrProtocol
	}
	end := p.end()
	if r.fin && end > r.final || end > r.committed && end-r.committed > wire.Window {
		return wire.ErrProtocol
	}
	if end <= r.committed {
		r.duplicates += uint64(len(p.data))
		return nil
	}
	original := uint64(len(p.data))
	if p.at < r.committed {
		p.data = p.data[r.committed-p.at:]
		p.at = r.committed
	}
	i := sort.Search(len(r.chunks), func(i int) bool { return r.chunks[i].end() > p.at })
	// Common path: no overlap and almost always an append.
	if i == len(r.chunks) || end <= r.chunks[i].at {
		if len(r.chunks) >= wire.MaxSegments*2 {
			return wire.ErrProtocol
		}
		if original != uint64(len(p.data)) {
			p.data = bytes.Clone(p.data)
		}
		r.insert(i, p)
		r.duplicates += original - uint64(len(p.data))
		return nil
	}
	// Verify ALL intersections before changing the buffer. Split the incoming
	// slice, never the existing one. Clone small holes so they can't pin a
	// MaxData-sized allocation for every one-byte interval.
	pos := p.at
	var holes []piece
	for j := i; j < len(r.chunks) && r.chunks[j].at < end; j++ {
		q := r.chunks[j]
		if q.at > pos {
			holes = append(holes, piece{pos, bytes.Clone(p.data[pos-p.at : q.at-p.at]), p.path})
		}
		a, b := max(q.at, p.at), min(q.end(), end)
		if !bytes.Equal(p.data[a-p.at:b-p.at], q.data[a-q.at:b-q.at]) {
			return wire.ErrProtocol
		}
		pos = b
	}
	if pos < end {
		holes = append(holes, piece{pos, bytes.Clone(p.data[pos-p.at:]), p.path})
	}
	if len(r.chunks)+len(holes) > wire.MaxSegments*2 {
		return wire.ErrProtocol
	}
	for _, h := range holes {
		for i < len(r.chunks) && r.chunks[i].at < h.at {
			i++
		}
		r.insert(i, h)
		original -= uint64(len(h.data))
	}
	r.duplicates += original
	return nil
}

func (r *receive) insert(i int, p piece) {
	r.chunks = append(r.chunks, piece{})
	copy(r.chunks[i+1:], r.chunks[i:])
	r.chunks[i] = p
	r.buffered += uint64(len(p.data))
	r.peak = max(r.peak, r.buffered)
}

func (r *receive) gap() uint64 {
	if len(r.chunks) > 0 && r.chunks[0].at > r.committed {
		return r.chunks[0].at
	}
	return 0
}

func (r *receive) available() []byte {
	if len(r.chunks) == 0 || r.chunks[0].at != r.committed {
		return nil
	}
	return r.chunks[0].data
}

func (r *receive) commit(n int) error {
	if n <= 0 || n > len(r.available()) {
		return wire.ErrProtocol
	}
	p := &r.chunks[0]
	r.committed += uint64(n)
	r.buffered -= uint64(n)
	r.delivered[p.path] += uint64(n)
	if n < len(p.data) {
		p.at += uint64(n)
		p.data = p.data[n:]
	} else {
		*p = piece{}
		r.chunks = r.chunks[1:]
	}
	return nil
}
