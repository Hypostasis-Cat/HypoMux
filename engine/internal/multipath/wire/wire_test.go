package wire

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"net/netip"
	"testing"
	"testing/iotest"
)

func TestDualWireTarget(t *testing.T) {
	for _, tc := range []struct{ addr, encoded string }{
		{"1.1.1.1:443", "0101010101bb"},
		{"[2400:3200::1]:443", "2400320000000000000000000000000101bb"},
	} {
		a := netip.MustParseAddrPort(tc.addr)
		b := Target(a)
		if got, ok := ParseTarget(b); !ok || got != a || hex.EncodeToString(b) != tc.encoded {
			t.Fatal(tc, got)
		}
	}
	for _, addr := range []string{"[::ffff:8.8.8.8]:443", "[2400:3200::1%4]:443", "[2400:3200::1]:0"} {
		if Target(netip.MustParseAddrPort(addr)) != nil {
			t.Fatal(addr)
		}
	}
	for _, n := range []int{0, 5, 6, 7, 17, 18, 19} {
		if _, ok := ParseTarget(make([]byte, n)); ok {
			t.Fatal("malformed address", n)
		}
	}
}

func TestGoldenData(t *testing.T) {
	const vector = "150000000000000b01020304050607080000000000000003616263"
	var b bytes.Buffer
	const id = 0x0102030405060708
	if err := WriteData(&b, make([]byte, 64), id, 3, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(b.Bytes()) != vector {
		t.Fatalf("%x", b.Bytes())
	}
	raw := bytes.Clone(b.Bytes())
	for i := range raw {
		if _, _, err := ReadData(bytes.NewReader(raw[:i]), id); err == nil {
			t.Fatalf("truncated at %d", i)
		}
	}
	off, data, err := ReadData(iotest.OneByteReader(&b), id)
	if err != nil || off != 3 || string(data) != "abc" {
		t.Fatal(off, data, err)
	}
	for _, field := range []int{0, 1, 2, 3, 4, 8, 16} {
		x := bytes.Clone(raw)
		x[field] = 255
		if field == 16 {
			be.PutUint64(x[16:], math.MaxUint64)
		}
		if _, _, err = ReadData(bytes.NewReader(x), id); !errors.Is(err, ErrProtocol) {
			t.Fatalf("field %d: %v", field, err)
		}
	}
}

func TestSyncAndJoin(t *testing.T) {
	s := State{Sequence: 1, Committed: 4, GapEnd: 6, Delivered: [MaxPaths]uint64{3, 1}}
	var b bytes.Buffer
	if err := s.Frame(9).Write(&b); err != nil {
		t.Fatal(err)
	}
	f, err := Read(iotest.OneByteReader(&b))
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeState(f)
	if err != nil || got != s {
		t.Fatal(got, err)
	}
	for _, bad := range []State{{}, {Sequence: 1, Committed: 4}, {Sequence: 1, Flags: Complete}, {Sequence: 1, GapEnd: Window + 1}, {Sequence: 1, Final: 1}} {
		if _, e := DecodeState(bad.Frame(9)); e == nil {
			t.Fatal("bad state accepted", bad)
		}
	}
	key := Ticket{1, 4, 6}
	j, i, g, err := ParseJoin(Frame{Kind: Join, Body: key.JoinBody(1, 2)})
	if j != key || i != 1 || g != 2 || err != nil {
		t.Fatal("join", err)
	}
	if err = (Frame{Kind: Hello, Flow: 5, Body: []byte{1}}).Write(shortWriter{}); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
}

func TestSharedStreamDataAndProbeBounds(t *testing.T) {
	for _, f := range []Frame{
		{Kind: Data, Body: make([]byte, 8)},
		{Kind: Data, Body: make([]byte, MaxData+9)},
		{Kind: Data, Body: bytes.Repeat([]byte{255}, 9)},
		{Kind: Data, Flags: 1, Body: make([]byte, 9)},
		{Kind: Sync, Body: make([]byte, syncSize)},
	} {
		if _, _, err := DecodeData(f); !errors.Is(err, ErrProtocol) {
			t.Fatal("accepted invalid TCP frame", f.Kind)
		}
	}
	for _, size := range []int{0, ProbeSize - 1, ProbeSize + 1} {
		if err := (Frame{Flow: 1, Kind: Sample, Body: make([]byte, size)}).Write(io.Discard); !errors.Is(err, ErrProtocol) {
			t.Fatal("wrong sample size", size)
		}
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

func FuzzRead(f *testing.F) {
	f.Add([]byte{})
	for _, k := range []Kind{Open, Hello, HelloAt, Probe, ProbeOK, Sample, Join, Sync, Data} {
		var b bytes.Buffer
		size := map[Kind]int{Open: 6, Hello: 1, HelloAt: 2, Probe: 6, Sample: ProbeSize, Join: KeySize + 5, Sync: syncSize, Data: 11}[k]
		_ = (Frame{Kind: k, Flow: 1, Body: make([]byte, size)}).Write(&b)
		f.Add(b.Bytes())
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		p, e := Read(bytes.NewReader(b))
		if e != nil {
			return
		}
		var out bytes.Buffer
		if e = p.Write(&out); e != nil || !bytes.HasPrefix(b, out.Bytes()) {
			t.Fatal("round trip")
		}
		if p.Kind == Sync {
			_, _ = DecodeState(p)
		}
		if p.Kind == Join {
			_, _, _, _ = ParseJoin(p)
		}
		if p.Kind == Data {
			_, _, _ = ReadData(bytes.NewReader(b), p.Flow)
			_, _, _ = DecodeData(p)
		}
	})
}
