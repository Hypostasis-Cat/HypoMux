package wire

import (
	"bytes"
	"math"
	"testing"
)

func TestModeHandshakeAndLegacyCompatibility(t *testing.T) {
	for _, udp := range []bool{true, false} {
		for _, mode := range []string{"", "auto", "speed", "latency", "redundant", "failover"} {
			for first := range MaxPaths {
				f, err := Begin(11, MaxPaths, first, mode, udp)
				if err != nil {
					t.Fatal(err)
				}
				var buf bytes.Buffer
				if err := f.Write(&buf); err != nil {
					t.Fatal(err)
				}
				got, err := Read(&buf)
				if err != nil {
					t.Fatal(err)
				}
				count, slot, decoded, err := ParseBegin(got)
				if err != nil || count != MaxPaths || slot != first {
					t.Fatal(got, err)
				}
				if mode == "" || mode == ModeAuto {
					if decoded != "" || udp && got.Kind != UDPBond ||
						!udp && (first == 0 && got.Kind != Hello || first != 0 && got.Kind != HelloAt) {
						t.Fatal("legacy frame changed", got)
					}
				} else if decoded != mode || udp && got.Kind != UDPBondMode || !udp && got.Kind != HelloMode {
					t.Fatal("mode lost", got, decoded)
				}
			}
		}
	}
	if _, err := Begin(9, 2, 1, "unknown", true); err == nil {
		t.Fatal("invalid mode")
	}
	for _, k := range []Kind{HelloMode, UDPBondMode} {
		for _, body := range [][]byte{nil, {2, 0}, {2, 0, 0}, {2, 0, 5}, {0, 0, 1}, {5, 0, 1}, {3, 3, 1}, {1, 0, 1, 1}} {
			if _, _, _, err := ParseBegin(Frame{Kind: k, Flow: 9, Body: body}); err == nil {
				t.Fatal("invalid mode or path accepted", k, body)
			}
		}
	}
}

func TestRedundantSequenceWindow(t *testing.T) {
	var w DatagramWindow
	for _, id := range []uint32{math.MaxUint32 - 1, 0, math.MaxUint32, 2, 1, 4096} {
		var frame []byte
		if err := SendDatagram(id, repairV6, []byte("same payload"), func(b []byte) error {
			frame = bytes.Clone(b)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !w.First(frame) || w.First(frame) {
			t.Fatal("dedup or wrap", id)
		}
	}
	if w.First(make([]byte, fragmentHeader)) {
		t.Fatal("too old duplicate")
	}
}
