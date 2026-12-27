package wire

// Empty and auto deliberately retain the original handshakes. An explicit
// mode is negotiated once, on the authenticated session, never on a JOIN.
// A peer which predates the mode frames rejects them before any origin dial.
const (
	ModeAuto      = "auto"
	ModeSpeed     = "speed"
	ModeLatency   = "latency"
	ModeRedundant = "redundant"
	ModeFailover  = "failover"
)

var modes = [...]string{ModeAuto, ModeSpeed, ModeLatency, ModeRedundant, ModeFailover}

func BondingCode(mode string) (byte, bool) {
	if mode == "" {
		return 0, true
	}
	for i, name := range modes {
		if mode == name {
			return byte(i), true
		}
	}
	return 0, false
}

// Begin is the only frame that may create a new TCP flow or UDP mapping.
func Begin(id uint64, count, first int, mode string, udp bool) (Frame, error) {
	code, ok := BondingCode(mode)
	if !ok || id == 0 || count < 1 || count > MaxPaths || first < 0 || first >= count {
		return Frame{}, ErrProtocol
	}
	f := Frame{Kind: HelloAt, Flow: id, Body: []byte{byte(count), byte(first)}}
	switch {
	case code != 0:
		f.Kind = HelloMode
		if udp {
			f.Kind = UDPBondMode
		}
		f.Body = append(f.Body, code)
	case udp:
		f.Kind = UDPBond
	case first == 0:
		f.Kind, f.Body = Hello, f.Body[:1]
	}
	return f, nil
}

// ParseBegin checks semantic bounds before the server reserves a ticket.
func ParseBegin(f Frame) (count, first int, mode string, err error) {
	if f.Flow == 0 || !valid(f.Kind, f.Flags, uint32(len(f.Body))) {
		return 0, 0, "", ErrProtocol
	}
	switch f.Kind {
	case Hello:
	case HelloMode, UDPBondMode:
		if f.Body[2] == 0 || int(f.Body[2]) >= len(modes) {
			return 0, 0, "", ErrProtocol
		}
		mode = modes[f.Body[2]]
		first = int(f.Body[1])
	case HelloAt, UDPBond:
		first = int(f.Body[1])
		if f.Kind == HelloAt && first == 0 {
			return 0, 0, "", ErrProtocol
		}
	default:
		return 0, 0, "", ErrProtocol
	}
	count = int(f.Body[0])
	if count > MaxPaths || first >= count {
		return 0, 0, "", ErrProtocol
	}
	return count, first, mode, nil
}
