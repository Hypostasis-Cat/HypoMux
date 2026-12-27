package wire

import (
	"bytes"
	"math"
	"net/netip"
	"testing"
	"time"
)

var repairV4 = netip.MustParseAddrPort("192.0.2.1:7443")
var repairV6 = netip.MustParseAddrPort("[2001:db8::1]:7443")
var repairTime = time.Unix(1000, 0)

func repairFrames(t *testing.T, addr netip.AddrPort, base uint32, n int) ([][]byte, []byte) {
	t.Helper()
	s := DatagramSender{seq: base - 1}
	var e RepairEncoder
	var frames [][]byte
	var parity []byte
	for i := range repairCount {
		payload := bytes.Repeat([]byte{byte(i + 1)}, n-i%3)
		if err := s.Send(addr, payload, func(b []byte) error {
			frames = append(frames, bytes.Clone(b))
			parity = e.Add(b, repairTime.Add(time.Duration(i)*time.Millisecond))
			clear(b) // the send buffer may be reused immediately
			if parity != nil && i != repairCount-1 {
				t.Fatal("early repair")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return frames, parity
}

func noRepair(t *testing.T, r *RepairReceiver, b []byte, now time.Time) {
	t.Helper()
	if _, _, ok := r.Accept(b, now); ok {
		t.Fatal("unexpected packet")
	}
	if _, _, ok := r.Pending(); ok {
		t.Fatal("unexpected pending packet")
	}
}

func TestRepairSingleLoss(t *testing.T) {
	for _, addr := range []netip.AddrPort{repairV4, repairV6} {
		frames, parity := repairFrames(t, addr, 9, fragmentSize)
		header := 7 + len(Target(addr))
		if len(parity) != header+19+fragmentSize || parity[6] != 0x40 || be.Uint32(parity) != 9 {
			t.Fatal("unexpected repair format")
		}
		var legacy DatagramReceiver
		if _, _, ok := legacy.Accept(parity); ok {
			t.Fatal("legacy decoder must ignore repairs")
		}
		for lost := range frames {
			for _, first := range []bool{false, true} {
				var r RepairReceiver
				if first {
					noRepair(t, &r, parity, repairTime)
					noRepair(t, &r, parity, repairTime)
				}
				for i := len(frames) - 1; i >= 0; i-- {
					if i == lost {
						continue
					}
					a, p, ok := r.Accept(frames[i], repairTime)
					if !ok || a != addr || !bytes.Equal(p, frames[i][header:]) {
						t.Fatalf("ordinary frame %d waited for %d", i, lost)
					}
				}
				var a netip.AddrPort
				var p []byte
				var ok bool
				if first {
					a, p, ok = r.Pending()
				} else {
					a, p, ok = r.Accept(parity, repairTime)
				}
				if !ok || a != addr || !bytes.Equal(p, frames[lost][header:]) {
					t.Fatalf("missing repair: %s slot=%d parityFirst=%t", addr, lost, first)
				}
				if _, _, ok = r.Pending(); ok {
					t.Fatal("second repair")
				}
				for _, f := range frames {
					noRepair(t, &r, f, repairTime.Add(time.Second))
				}
				noRepair(t, &r, parity, repairTime.Add(time.Second))
			}
		}
	}
}

func TestRepairTwoLossesAndExpiry(t *testing.T) {
	frames, parity := repairFrames(t, repairV4, 1, 120)
	var r RepairReceiver
	for _, f := range frames[:6] {
		if _, _, ok := r.Accept(f, repairTime); !ok {
			t.Fatal("normal packet lost")
		}
		noRepair(t, &r, f, repairTime)
	}
	noRepair(t, &r, parity, repairTime)
	noRepair(t, &r, parity, repairTime)
	for _, f := range frames[6:] {
		if _, _, ok := r.Accept(f, repairTime.Add(repairTTL)); !ok {
			t.Fatal("expired group blocked a normal packet")
		}
		if _, _, ok := r.Pending(); ok {
			t.Fatal("repair beyond deadline")
		}
	}
	noRepair(t, &r, parity, repairTime.Add(time.Second))
}

func TestRepairIntegrity(t *testing.T) {
	frames, parity := repairFrames(t, repairV6, 1, 64)
	check := func(p []byte) {
		t.Helper()
		var r RepairReceiver
		for i, f := range frames {
			if i == 2 { // short packet, including two bytes of padding
				continue
			}
			if _, _, ok := r.Accept(f, repairTime); !ok {
				t.Fatal("normal packet lost")
			}
		}
		noRepair(t, &r, p, repairTime)
		if _, _, ok := r.Accept(frames[2], repairTime); !ok {
			t.Fatal("bad repair suppressed original")
		}
	}
	for i := range parity {
		b := bytes.Clone(parity)
		b[i] ^= 1
		check(b)
		check(parity[:i])
	}
	check(append(bytes.Clone(parity), 0))
	b := bytes.Clone(parity)
	be.PutUint32(b, math.MaxUint32-6)
	check(b)
	b = bytes.Clone(parity)
	mapped := netip.MustParseAddr("::ffff:192.0.2.1").As16()
	copy(b[8:], mapped[:])
	check(b)
	frames[0][len(frames[0])-1] ^= 1
	check(parity) // corrupted input would otherwise corrupt the repaired packet
	frames[0][len(frames[0])-1] ^= 1
	frames[0][22] ^= 1
	check(parity) // different address
}

func TestRepairEncoderSkipsIneligibleGroups(t *testing.T) {
	for name, change := range map[string]func([]byte, *time.Time) []byte{
		"gap":       func(b []byte, _ *time.Time) []byte { return nil },
		"order":     func(b []byte, _ *time.Time) []byte { b[3]++; return b },
		"port":      func(b []byte, _ *time.Time) []byte { b[12]++; return b },
		"invalid":   func(b []byte, _ *time.Time) []byte { b[11], b[12] = 0, 0; return b },
		"size":      func(b []byte, _ *time.Time) []byte { b[5] = 1; return b[:14] },
		"truncated": func(b []byte, _ *time.Time) []byte { return b[:14] },
		"empty":     func(b []byte, _ *time.Time) []byte { b[5] = 0; return b[:13] },
		"fragment":  func(b []byte, _ *time.Time) []byte { b[6] = 1; return b },
		"other":     func(b []byte, _ *time.Time) []byte { b[6] = 0x40; return b },
		"timeout":   func(b []byte, now *time.Time) []byte { *now = now.Add(repairSpan + 1); return b },
	} {
		t.Run(name, func(t *testing.T) {
			var e RepairEncoder
			frames, _ := repairFrames(t, repairV4, 1, 64)
			now := repairTime
			for i, f := range frames {
				if i == 4 {
					f = change(f, &now)
				}
				if f != nil && e.Add(f, now) != nil {
					t.Fatal("ineligible group protected")
				}
			}
			frames, expected := repairFrames(t, repairV4, 9, 64)
			var got []byte
			for _, f := range frames {
				got = e.Add(f, now)
			}
			if got == nil || !bytes.Equal(got, expected) {
				t.Fatal("ineligible group affected next group")
			}
		})
	}
}

func TestRepairWindowAndWrap(t *testing.T) {
	var r RepairReceiver
	frames, p := repairFrames(t, repairV4, math.MaxUint32-6, 48)
	if p != nil {
		t.Fatal("group straddled wrap")
	}
	for _, f := range frames {
		if _, _, ok := r.Accept(f, repairTime); !ok {
			t.Fatal("ordinary frame dropped at wrap")
		}
	}
	start, p := repairFrames(t, repairV4, 1, 48)
	for _, f := range start[1:] {
		if _, _, ok := r.Accept(f, repairTime); !ok {
			t.Fatal("wrapped data dropped")
		}
	}
	if _, _, ok := r.Accept(p, repairTime); !ok {
		t.Fatal("wrapped repair dropped")
	}
	for _, f := range frames {
		noRepair(t, &r, f, repairTime)
	}
	for _, base := range []uint32{129, 2049, 999993} {
		next, _ := repairFrames(t, repairV4, base, 48)
		if _, _, ok := r.Accept(next[0], repairTime); !ok {
			t.Fatal("legitimate jump dropped")
		}
		noRepair(t, &r, start[0], repairTime)
		noRepair(t, &r, p, repairTime)
	}
}

func TestRepairReorderingWindow(t *testing.T) {
	for _, newer := range []uint32{121, 129, 137} {
		t.Run("newer group", func(t *testing.T) {
			var r RepairReceiver
			frames, parity := repairFrames(t, repairV4, 1, 48)
			for _, f := range frames[1:] {
				if _, _, ok := r.Accept(f, repairTime); !ok {
					t.Fatal("ordinary frame dropped")
				}
			}
			next, _ := repairFrames(t, repairV4, newer, 48)
			if _, _, ok := r.Accept(next[0], repairTime); !ok {
				t.Fatal("new group dropped")
			}
			_, _, restored := r.Accept(parity, repairTime)
			if restored != (newer == 121) {
				t.Fatalf("wrong repair window at %d", newer)
			}
			if _, _, ok := r.Accept(frames[0], repairTime); ok == restored {
				t.Fatal("original must be delivered exactly once")
			}
		})
	}
}

func TestRepairReceiverFragmentsAndEmpty(t *testing.T) {
	var r RepairReceiver
	var s DatagramSender
	var e RepairEncoder
	for _, n := range []int{0, 1025, MaxUDP6} {
		payload := bytes.Repeat([]byte{byte(n)}, n)
		var parts [][]byte
		err := s.Send(repairV6, payload, func(f []byte) error {
			if e.Add(f, repairTime) != nil {
				t.Fatal("protected fragment")
			}
			parts = append(parts, bytes.Clone(f))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		for i := len(parts) - 1; i >= 0; i-- {
			if i != 0 {
				noRepair(t, &r, parts[i], repairTime)
				continue
			}
			addr, data, ok := r.Accept(parts[i], repairTime)
			if !ok || addr != repairV6 || !bytes.Equal(data, payload) {
				t.Fatalf("normal reassembly failed at size %d", n)
			}
		}
		for _, f := range parts {
			noRepair(t, &r, f, repairTime)
		}
	}
}
