// Package wire defines the experimental, single-flow HypoMux protocol.
// ALPN separates this profile from any future general-purpose relay.
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/netip"
)

const (
	ALPN        = "hypomux-mp-lab/1"
	MaxPaths    = 4
	MaxData     = 32 << 10
	Window      = 4 << 20
	MaxSegments = 512
	HeaderSize  = 16
	KeySize     = 32
	ProbeSize   = 16 << 10
)

type Kind byte

const (
	Hello       Kind = 0x01
	Welcome     Kind = 0x02
	Join        Kind = 0x03
	JoinOK      Kind = 0x04
	HelloAt     Kind = 0x05 // nonzero first slot if an automatic path is down
	Probe       Kind = 0x06
	ProbeOK     Kind = 0x07
	Sample      Kind = 0x08
	Associate   Kind = 0x09 // one dedicated QUIC DATAGRAM association
	UDPBond     Kind = 0x0a // one shared datagram mapping, count and first index
	UDPJoin     Kind = 0x0b // ticket + index + generation
	UDPPing     Kind = 0x0c // bidirectional health check, no payload
	UDPClose    Kind = 0x0d // release all paths of the association
	HelloMode   Kind = 0x0e // count, initial slot and explicit bonding mode
	UDPBondMode Kind = 0x0f // same fields for a shared UDP mapping
	Open        Kind = 0x10
	OpenOK      Kind = 0x11
	OpenErr     Kind = 0x12
	Ready       Kind = 0x13
	Bind        Kind = 0x14
	Data        Kind = 0x15
	Reset       Kind = 0x1a
	Sync        Kind = 0x25
)

const (
	Fin byte = 1 << iota
	FinAck
	Complete
)

var ErrProtocol = errors.New("invalid multipath frame")
var be = binary.BigEndian

type Frame struct {
	Kind  Kind
	Flags byte
	Flow  uint64
	Body  []byte
}

func valid(k Kind, flags byte, n uint32) bool {
	if k != Sync && flags != 0 {
		return false
	}
	switch k {
	case Hello, Bind, OpenErr:
		return n == 1
	case HelloAt, UDPBond:
		return n == 2
	case HelloMode, UDPBondMode:
		return n == 3
	case Sample:
		return n == ProbeSize
	case Welcome:
		return n == KeySize
	case Join, UDPJoin:
		return n == KeySize+5
	case JoinOK, OpenOK, Ready, Reset, ProbeOK, Associate, UDPPing, UDPClose:
		return n == 0
	case Open, Probe:
		return n == 6 || n == 18
	case Data:
		return n > 8 && n <= MaxData+8
	case Sync:
		return n == syncSize && flags & ^byte(Fin|FinAck|Complete) == 0 &&
			(flags&Complete == 0 || flags&(Fin|FinAck) == (Fin|FinAck))
	default:
		return false
	}
}

func readHeader(r io.Reader) (Frame, uint32, error) {
	var b [HeaderSize]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return Frame{}, 0, err
	}
	f := Frame{Kind: Kind(b[0]), Flags: b[1], Flow: be.Uint64(b[8:])}
	n := be.Uint32(b[4:])
	if b[2] != 0 || b[3] != 0 || f.Flow == 0 || !valid(f.Kind, f.Flags, n) {
		return Frame{}, 0, ErrProtocol
	}
	return f, n, nil
}

func Read(r io.Reader) (Frame, error) {
	f, n, err := readHeader(r)
	if err != nil {
		return Frame{}, err
	}
	f.Body = make([]byte, n)
	if _, err = io.ReadFull(r, f.Body); err != nil {
		return Frame{}, err
	}
	return f, nil
}

func Expect(r io.Reader, kind Kind, flow uint64) ([]byte, error) {
	f, err := Read(r)
	if err != nil {
		return nil, err
	}
	if f.Kind != kind || f.Flow != flow {
		return nil, fmt.Errorf("%w: unexpected type or flow", ErrProtocol)
	}
	return f.Body, nil
}

func header(buf []byte, k Kind, flags byte, id uint64, n int) {
	buf[0], buf[1] = byte(k), flags
	be.PutUint16(buf[2:], 0)
	be.PutUint32(buf[4:], uint32(n))
	be.PutUint64(buf[8:], id)
}

func (f Frame) Write(w io.Writer) error {
	if f.Flow == 0 || len(f.Body) > MaxData+8 || !valid(f.Kind, f.Flags, uint32(len(f.Body))) {
		return ErrProtocol
	}
	p := make([]byte, HeaderSize+len(f.Body))
	header(p, f.Kind, f.Flags, f.Flow, len(f.Body))
	copy(p[HeaderSize:], f.Body)
	return write(w, p)
}

func write(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

// WriteData reuses the path writer's scratch space. The retained payload
// remains immutable while another path is repairing a missing interval.
func WriteData(w io.Writer, scratch []byte, id, offset uint64, data []byte) error {
	if id == 0 || len(data) == 0 || len(data) > MaxData || offset > math.MaxUint64-uint64(len(data)) || len(scratch) < HeaderSize+8+len(data) {
		return ErrProtocol
	}
	header(scratch, Data, 0, id, 8+len(data))
	be.PutUint64(scratch[HeaderSize:], offset)
	n := copy(scratch[HeaderSize+8:], data)
	return write(w, scratch[:HeaderSize+8+n])
}

func ReadData(r io.Reader, id uint64) (uint64, []byte, error) {
	f, n, err := readHeader(r)
	if err != nil {
		return 0, nil, err
	}
	if f.Kind != Data || f.Flow != id {
		return 0, nil, ErrProtocol
	}
	var b [8]byte
	if _, err = io.ReadFull(r, b[:]); err != nil {
		return 0, nil, err
	}
	offset := be.Uint64(b[:])
	if offset > math.MaxUint64-uint64(n-8) {
		return 0, nil, ErrProtocol
	}
	data := make([]byte, n-8)
	_, err = io.ReadFull(r, data)
	return offset, data, err
}

// DecodeData dispatches a bounded frame read from a shared TCP stream.
func DecodeData(f Frame) (uint64, []byte, error) {
	if f.Kind != Data || len(f.Body) <= 8 || len(f.Body) > MaxData+8 || f.Flags != 0 {
		return 0, nil, ErrProtocol
	}
	offset := be.Uint64(f.Body)
	if offset > math.MaxUint64-uint64(len(f.Body)-8) {
		return 0, nil, ErrProtocol
	}
	return offset, f.Body[8:], nil
}

func Target(a netip.AddrPort) []byte {
	if !a.IsValid() || a.Addr().Zone() != "" || a.Addr().Is4In6() || a.Port() == 0 {
		return nil
	}
	return be.AppendUint16(a.Addr().AsSlice(), a.Port())
}

// Frame length selects the address family. Reject mapped IPv4 so each
// destination has one canonical encoding and one applicable policy.
func ParseTarget(b []byte) (netip.AddrPort, bool) {
	if len(b) != 6 && len(b) != 18 {
		return netip.AddrPort{}, false
	}
	ip, ok := netip.AddrFromSlice(b[:len(b)-2])
	port := be.Uint16(b[len(b)-2:])
	if !ok || ip.Is4In6() || port == 0 {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ip, port), true
}

type Ticket [KeySize]byte

func (t Ticket) JoinBody(index byte, generation uint32) []byte {
	p := make([]byte, KeySize+5)
	copy(p, t[:])
	p[KeySize] = index
	be.PutUint32(p[KeySize+1:], generation)
	return p
}

func ParseJoin(f Frame) (Ticket, byte, uint32, error) {
	if f.Kind != Join || len(f.Body) != KeySize+5 {
		return Ticket{}, 0, 0, ErrProtocol
	}
	index, generation := f.Body[KeySize], be.Uint32(f.Body[KeySize+1:])
	if index >= MaxPaths || generation == 0 {
		return Ticket{}, 0, 0, ErrProtocol
	}
	return Ticket(f.Body[:KeySize]), index, generation, nil
}

// A snapshot folds cumulative ACK, gap, FIN, FIN_ACK and liveness into
// one idempotent message. A new snapshot can always replace a queued one.
// Only TCP-committed bytes contribute to Delivered, never duplicates.
type State struct {
	Flags                    byte
	Sequence, Echo, Arrived  uint64
	Final, Committed, GapEnd uint64
	Delivered                [MaxPaths]uint64
	Repaired                 [MaxPaths]uint64
}

const syncSize = 8 * (6 + 2*MaxPaths)

func (s State) Frame(id uint64) Frame {
	b := make([]byte, 0, syncSize)
	for _, v := range [...]uint64{s.Sequence, s.Echo, s.Arrived, s.Final, s.Committed, s.GapEnd} {
		b = be.AppendUint64(b, v)
	}
	for _, v := range s.Delivered {
		b = be.AppendUint64(b, v)
	}
	for _, v := range s.Repaired {
		b = be.AppendUint64(b, v)
	}
	return Frame{Kind: Sync, Flow: id, Flags: s.Flags, Body: b}
}

func DecodeState(f Frame) (State, error) {
	if f.Kind != Sync || !valid(f.Kind, f.Flags, uint32(len(f.Body))) {
		return State{}, ErrProtocol
	}
	b := f.Body
	next := func() uint64 { v := be.Uint64(b); b = b[8:]; return v }
	s := State{Flags: f.Flags, Sequence: next(), Echo: next(), Arrived: next(), Final: next(), Committed: next(), GapEnd: next()}
	var total uint64
	for i := range s.Delivered {
		v := next()
		if v > s.Committed-total {
			return State{}, ErrProtocol
		}
		total += v
		s.Delivered[i] = v
	}
	for i := range s.Repaired {
		s.Repaired[i] = next()
	}
	if s.Sequence == 0 || total != s.Committed || (s.Flags&Fin == 0 && s.Final != 0) ||
		s.GapEnd != 0 && (s.GapEnd <= s.Committed || s.GapEnd-s.Committed > Window) {
		return State{}, ErrProtocol
	}
	return s, nil
}
