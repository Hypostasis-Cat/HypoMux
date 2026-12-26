package flow

import (
	"bytes"
	"math"
	"math/rand/v2"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

func TestReorderOverlapsAndPartialCommit(t *testing.T) {
	var r receive
	if err := r.finish(10); err != nil {
		t.Fatal(err)
	}
	for _, p := range []piece{{4, []byte("ef"), 1}, {1, []byte("bc"), 0}, {8, []byte("ij"), 1}, {0, []byte("abcdefghij"), 2}} {
		if err := r.add(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.add(piece{3, []byte("dXf"), 3}); err == nil {
		t.Fatal("accepted conflict")
	}
	if r.buffered != 10 || r.duplicates != 6 {
		t.Fatal(r)
	}
	var out []byte
	for r.available() != nil {
		out = append(out, r.available()[0])
		if err := r.commit(1); err != nil {
			t.Fatal(err)
		}
	}
	if string(out) != "abcdefghij" || r.delivered != [4]uint64{2, 4, 4, 0} || r.buffered != 0 {
		t.Fatal(out, r)
	}
	if err := r.add(piece{0, out, 1}); err != nil || r.duplicates != 16 || r.available() != nil {
		t.Fatal(err, r)
	}
	if r.finish(9) == nil || r.add(piece{10, []byte{1}, 0}) == nil || r.commit(1) == nil {
		t.Fatal("invalid terminal state")
	}
}

func TestReorderRandom(t *testing.T) {
	for seed := uint64(0); seed < 80; seed++ {
		rnd := rand.New(rand.NewPCG(seed, 1))
		buf := make([]byte, 64<<10)
		for i := range buf {
			buf[i] = byte(rnd.Uint32())
		}
		var chunks []piece
		for i := 0; i < len(buf); {
			end := min(i+1+rnd.IntN(1400), len(buf))
			chunks = append(chunks, piece{uint64(i), buf[i:end], rnd.IntN(4)})
			if rnd.IntN(3) == 0 {
				chunks = append(chunks, chunks[len(chunks)-1])
			}
			i = end
		}
		rnd.Shuffle(len(chunks), func(i, j int) { chunks[i], chunks[j] = chunks[j], chunks[i] })
		var r receive
		var got []byte
		if err := r.finish(uint64(len(buf))); err != nil {
			t.Fatal(err)
		}
		for _, p := range chunks {
			if err := r.add(p); err != nil {
				t.Fatal(seed, err)
			}
			for r.available() != nil && rnd.IntN(3) > 0 {
				n := 1 + rnd.IntN(len(r.available()))
				got = append(got, r.available()[:n]...)
				if err := r.commit(n); err != nil {
					t.Fatal(err)
				}
			}
		}
		for len(r.available()) > 0 {
			got = append(got, r.available()...)
			if err := r.commit(len(r.available())); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(buf, got) || r.buffered != 0 || r.peak > wire.Window {
			t.Fatal(seed, r)
		}
	}
}

func TestBoundedWindow(t *testing.T) {
	var r receive
	if r.add(piece{math.MaxUint64, []byte{1}, 0}) == nil || r.add(piece{wire.Window, []byte{1}, 0}) == nil || r.finish(wire.Window+1) == nil {
		t.Fatal("range accepted")
	}
	for i := range 2 * wire.MaxSegments {
		if err := r.add(piece{uint64(2 * i), []byte{1}, 0}); err != nil {
			t.Fatal(err)
		}
	}
	if r.add(piece{9999, []byte{1}, 0}) == nil {
		t.Fatal("unbounded range count")
	}
	var s send
	b := make([]byte, wire.MaxData)
	for s.credit(len(b)) {
		if err := s.append(b); err != nil {
			t.Fatal(err)
		}
	}
	if s.next != wire.Window || s.append([]byte{1}) == nil {
		t.Fatal(s.next)
	}
	if s.ack(wire.State{Committed: 1}) == nil {
		t.Fatal("acknowledged undispatched data")
	}
	s.dispatched = s.next
	if err := s.ack(wire.State{Committed: 17, Delivered: [4]uint64{17}}); err != nil || s.queue[0].at != 17 {
		t.Fatal(err)
	}
	if err := s.ack(wire.State{Committed: 1}); err != nil || s.acked != 17 {
		t.Fatal("stale ACK", err)
	}
	if s.ack(wire.State{Committed: s.next, Flags: wire.FinAck}) == nil {
		t.Fatal("premature FIN_ACK")
	}
	if err := s.ack(wire.State{Committed: s.next, Delivered: [4]uint64{s.next}}); err != nil || len(s.queue) != 0 {
		t.Fatal(err)
	}
}
