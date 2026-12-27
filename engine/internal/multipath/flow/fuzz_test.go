package flow

import (
	"bytes"
	"testing"
)

// Compare partial, overlapping and out-of-order arrivals against a byte
// model with independent first-arrival ownership. All bytes must agree.
func FuzzReceive(f *testing.F) {
	f.Add([]byte{5, 40, 1, 0, 0, 32, 2, 13, 9, 24, 3, 40})
	f.Add([]byte{0, 255, 3, 255, 127, 128, 2, 0})
	f.Fuzz(func(t *testing.T, ops []byte) {
		var src [256]byte
		var seen [256]bool
		var owner [256]int
		for i := range src {
			src[i] = byte(i)
		}
		var r receive
		if err := r.finish(256); err != nil {
			t.Fatal(err)
		}
		var output []byte
		var expected [4]uint64
		for step := 0; len(ops) >= 4 && step < 256; step++ {
			begin := int(ops[0])
			end := min(begin+int(ops[1])+1, len(src))
			path := int(ops[2]) % 4
			read := int(ops[3])
			ops = ops[4:]
			if err := r.add(piece{uint64(begin), src[begin:end], path}); err != nil {
				t.Fatal(err)
			}
			for i := begin; i < end; i++ {
				if !seen[i] {
					seen[i], owner[i] = true, path
				}
			}
			if n := min(read, len(r.available())); n > 0 {
				output = append(output, r.available()[:n]...)
				if err := r.commit(n); err != nil {
					t.Fatal(err)
				}
			}
			var buffered uint64
			for i := len(output); i < len(seen); i++ {
				if seen[i] {
					buffered++
				}
			}
			if !bytes.Equal(output, src[:len(output)]) || r.buffered != buffered || int(r.committed) != len(output) {
				t.Fatal("prefix or credit mismatch")
			}
		}
		if err := r.add(piece{0, src[:], 0}); err != nil {
			t.Fatal(err)
		}
		for p := r.available(); len(p) != 0; p = r.available() {
			output = append(output, p...)
			if err := r.commit(len(p)); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range owner {
			expected[p]++
		}
		if !bytes.Equal(output, src[:]) || expected != r.delivered || r.buffered != 0 {
			t.Fatal("attribution", expected, r.delivered)
		}
	})
}
