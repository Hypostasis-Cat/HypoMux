package wire

import (
	"bytes"
	"encoding/hex"
	"net/netip"
	"strings"
	"testing"
)

// These golden bytes are the lab/1 contract in protocol/multipath/v1.
func TestControlVectors(t *testing.T) {
	const id = 0x0102030405060708
	const flowID = "0102030405060708"
	var ticket Ticket
	for i := range ticket {
		ticket[i] = byte(i)
	}
	cases := []struct {
		frame Frame
		hex   string
	}{
		{Frame{Kind: Hello, Flow: id, Body: []byte{2}}, "0100000000000001" + flowID + "02"},
		{Frame{Kind: HelloAt, Flow: id, Body: []byte{2, 1}}, "0500000000000002" + flowID + "0201"},
		{Frame{Kind: HelloMode, Flow: id, Body: []byte{2, 0, 3}}, "0e00000000000003" + flowID + "020003"},
		{Frame{Kind: UDPBondMode, Flow: id, Body: []byte{2, 1, 4}}, "0f00000000000003" + flowID + "020104"},
		{Frame{Kind: Probe, Flow: id, Body: Target(netip.MustParseAddrPort("192.0.2.1:7443"))}, "0600000000000006" + flowID + "c00002011d13"},
		{Frame{Kind: ProbeOK, Flow: id}, "0700000000000000" + flowID},
		{Frame{Kind: Associate, Flow: id}, "0900000000000000" + flowID},
		{Frame{Kind: Sample, Flow: id, Body: make([]byte, ProbeSize)}, "0800000000004000" + flowID + strings.Repeat("00", ProbeSize)},
		{Frame{Kind: Join, Flow: id, Body: ticket.JoinBody(1, 2)}, "0300000000000025" + flowID +
			"000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f0100000002"},
		{Frame{Kind: Open, Flow: id, Body: Target(netip.MustParseAddrPort("192.0.2.1:7443"))}, "1000000000000006" + flowID + "c00002011d13"},
		{Frame{Kind: Ready, Flow: id}, "1300000000000000" + flowID},
		{State{Flags: Fin, Sequence: 11, Echo: 7, Arrived: 10, Final: 2, Committed: 6, GapEnd: 8,
			Delivered: [4]uint64{2, 4}, Repaired: [4]uint64{0, 1}}.Frame(id),
			"2501000000000070" + flowID + "000000000000000b0000000000000007000000000000000a" +
				"000000000000000200000000000000060000000000000008" +
				"00000000000000020000000000000004" + strings.Repeat("0", 48) + "0000000000000001" + strings.Repeat("0", 32)},
	}
	for _, c := range cases {
		var b bytes.Buffer
		if err := c.frame.Write(&b); err != nil || hex.EncodeToString(b.Bytes()) != c.hex {
			t.Fatalf("kind %x %x %v", c.frame.Kind, b.Bytes(), err)
		}
		decoded, err := Read(&b)
		if err != nil || b.Len() != 0 || decoded.Kind != c.frame.Kind || decoded.Flow != id || decoded.Flags != c.frame.Flags || !bytes.Equal(decoded.Body, c.frame.Body) {
			t.Fatal("decode", err)
		}
	}
}
