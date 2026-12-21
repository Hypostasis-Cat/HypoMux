package control

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

func TestFraming(t *testing.T) {
	for _, n := range []int{8, MaxFrame - 1, MaxFrame + 1, MaxFrame * 3} {
		r, _ := NewRequest("import", strings.Repeat("x", n))
		var wire bytes.Buffer
		if err := WriteMessage(&wire, r); err != nil {
			t.Fatal(err)
		}
		var got Request
		if err := ReadMessage(&wire, &got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Params[0], r.Params[0]) || got.ID != r.ID || wire.Len() != 0 {
			t.Fatal("message corruption")
		}
	}
	for _, n := range []uint32{0, MaxFrame + 1, ^uint32(0)} {
		buf := bytes.NewReader(binary.LittleEndian.AppendUint32(nil, n))
		if err := ReadMessage(buf, &Request{}); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("length %d: %v", n, err)
		}
	}
}
