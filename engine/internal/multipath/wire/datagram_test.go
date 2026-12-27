package wire

import (
	"bytes"
	"encoding/hex"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestDatagramBoundaries(t *testing.T) {
	for _, a := range []string{"192.0.2.1:7443", "[2001:db8::1]:7443"} {
		t.Run(a, func(t *testing.T) { testDatagramSizes(t, netip.MustParseAddrPort(a)) })
	}
}

func testDatagramSizes(t *testing.T, addr netip.AddrPort) {
	limit := MaxUDP
	if addr.Addr().Is6() {
		limit = MaxUDP6
	}
	for _, size := range []int{0, 1, 1024, 1025, 1400, 4096, limit, limit + 1} {
		var sender DatagramSender
		var receiver DatagramReceiver
		var frames [][]byte
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte(i / 97)
		}
		err := sender.Send(addr, payload, func(b []byte) error {
			frames = append(frames, bytes.Clone(b))
			return nil
		})
		if size > limit {
			if err != ErrProtocol || len(frames) != 0 {
				t.Fatal("oversized datagram emitted")
			}
			continue
		}
		if err != nil || len(frames) == 0 {
			t.Fatal(size, err)
		}
		golden := "00000001000100c00002011d1300"
		if addr.Addr().Is6() {
			golden = "0000000100018020010db80000000000000000000000011d1300"
		}
		if size == 1 && hex.EncodeToString(frames[0]) != golden {
			t.Fatal("datagram format changed")
		}
		slices.Reverse(frames)
		for i, frame := range frames {
			dst, got, ok := receiver.Accept(frame)
			if i == len(frames)-1 {
				if !ok || addr != dst || !bytes.Equal(payload, got) {
					t.Fatalf("reassembly failed for %d bytes", size)
				}
			} else {
				if ok {
					t.Fatal("incomplete datagram delivered")
				}
				if _, _, ok := receiver.Accept(frame); ok {
					t.Fatal("duplicate fragment counted")
				}
			}
		}
	}
}

func TestDatagramExpiryAndIsolation(t *testing.T) {
	var sender DatagramSender
	var receiver DatagramReceiver
	addr := netip.MustParseAddrPort("192.0.2.1:7443")
	var frames [][]byte
	send := func(b []byte) error { frames = append(frames, bytes.Clone(b)); return nil }
	_ = sender.Send(addr, make([]byte, 1500), send)
	_ = sender.Send(addr, []byte{5}, send)
	reject := func(b []byte) {
		t.Helper()
		if _, _, ok := receiver.Accept(b); ok {
			t.Fatal("unexpected datagram")
		}
	}
	reject(frames[0])
	wrong := bytes.Clone(frames[1])
	wrong[12]++
	reject(wrong)
	reject(frames[1][:len(frames[1])-1])
	reject(frames[0][:12])
	wrong[6] = 255
	reject(wrong)
	if _, data, ok := receiver.Accept(frames[2]); !ok || !bytes.Equal(data, []byte{5}) {
		t.Fatal("lost fragment blocked following packet")
	}
	receiver.slots[1].until = time.Now().Add(-time.Second)
	reject(frames[1])
}
