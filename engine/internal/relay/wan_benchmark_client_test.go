//go:build wanbenchmark

package relay

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha3"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

type wanResult struct {
	Bonding        string          `json:"bonding_mode,omitempty"`
	Fault          *wanFaultReport `json:"fault,omitempty"`
	QuarterPackets []int           `json:"udp_quarter_packets,omitempty"`
	MaxGapMS       float64         `json:"max_receive_gap_ms,omitempty"`
	disruption     *wanDisruption
	Direction      string            `json:"direction"`
	Carriers       map[string]string `json:"path_carriers"`
	Protocol       string            `json:"protocol"`
	TCPCarrier     string            `json:"tcp_carrier,omitempty"`
	Group          string            `json:"group"`
	Round          int               `json:"round"`
	Requested      int               `json:"requested_bytes"`
	Bytes          int               `json:"bytes"`
	Seconds        float64           `json:"seconds"`
	ReceiveSeconds float64           `json:"receiver_seconds,omitempty"`
	UnpacedUpload  bool              `json:"unpaced_upload,omitempty"`
	SenderSeconds  float64           `json:"sender_seconds,omitempty"`
	senderElapsed  time.Duration
	Mbps           float64           `json:"mbps"`
	QuarterMbps    []float64         `json:"tcp_quarter_mbps,omitempty"`
	SecondHalfMbps float64           `json:"second_half_mbps,omitempty"`
	Paths          map[string]uint64 `json:"path_bytes"`
	Offered        int               `json:"offered_mbps,omitempty"`
	Unique         int               `json:"unique_packets,omitempty"`
	Duplicate      int               `json:"duplicates,omitempty"`
	Loss           float64           `json:"loss_percent"`
	Error          string            `json:"error,omitempty"`
	confirmed      time.Duration     // local TCP upload, first write through verified receipt
}

func (r *wanResult) measure(d time.Duration) {
	r.Seconds = d.Seconds()
	if r.Seconds > 0 {
		r.Mbps = float64(r.Bytes) * 8 / 1e6 / r.Seconds
	}
}

// Wait until both slots are authenticated. No test data has been requested
// yet. Sample at the same timestamp to avoid consuming any counters.
func wanReady(ctx context.Context, exit remoteclient.Exit, epoch time.Time) bool {
	until := time.Now().Add(7 * time.Second)
	for time.Now().Before(until) {
		ready := true
		for i, src := range exit.Sources {
			s := exit.Options.Live.Sample(i, src.Index, epoch)
			if s.TCP+s.UDP != 1 {
				ready = false
			}
		}
		if ready {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
	return false
}

func wanDownload(parent context.Context, exit remoteclient.Exit, round int, group, protocol string, mib, rate int) wanResult {
	return wanTransfer(parent, exit, round, group, protocol, mib, rate, "down")
}

func wanTransfer(parent context.Context, exit remoteclient.Exit, round int, group, protocol string, sizeCode, rate int, direction string) wanResult {
	return wanTransferProfile(parent, exit, round, group, protocol, sizeCode, rate, direction, false, "")
}

func wanTransferProfile(parent context.Context, exit remoteclient.Exit, round int, group, protocol string, sizeCode, rate int, direction string, long bool, fault string) (r wanResult) {
	ctx, cancel := context.WithTimeout(parent, wanLimit(long))
	defer cancel()
	var req wanRequest
	copy(req[:], "HMW3")
	if long {
		req[3] = '4'
	}
	if direction == "up" {
		req[2] = 'U'
	}
	rand.Read(req[8:])
	binary.BigEndian.PutUint16(req[4:], uint16(sizeCode))
	r = wanResult{Round: round, Group: group, Protocol: protocol, Requested: req.blocks() * wanBlock, Paths: make(map[string]uint64), Bonding: exit.Options.BondingMode}
	if fault != "" {
		if !long || group != "both" || len(exit.Sources) != 2 || fault != "wired" && fault != "wifi" {
			r.Error = "invalid_fault"
			return r
		}
		d := &wanDisruption{label: fault}
		if fault == "wifi" {
			d.index = 1
		}
		r.disruption = d
		for i := range exit.Sources {
			exit.Wrap[i] = d.wrapper(i, exit.Wrap[i])
		}
		defer func() { r.Fault = d.report() }()
	}
	r.Direction = direction
	r.Carriers = make(map[string]string)
	if protocol == "udp" {
		binary.BigEndian.PutUint16(req[6:], uint16(rate))
		r.UnpacedUpload = req.burst()
		if !r.UnpacedUpload {
			r.Offered = rate
		}
	}
	exit.Options.Live = new(flow.Monitor)
	epoch := time.Now()
	if exit.Validate() != nil || !req.valid(protocol == "udp") || r.UnpacedUpload && fault != "" {
		r.Error = "invalid_config"
		return r
	}
	l, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(udpLoop))
	if err != nil {
		r.Error = "local_listener"
		return r
	}
	defer l.Close()
	auth := remoteclient.NewCredentials()
	type outcome struct {
		stats flow.Stats
		err   error
	}
	done := make(chan outcome, 1)
	go func() {
		c, err := l.AcceptTCP()
		if err != nil {
			done <- outcome{err: err}
			return
		}
		stats, err := exit.ServeSOCKS(ctx, c, auth)
		done <- outcome{stats, err}
	}()
	proxy := l.Addr().(*net.TCPAddr).AddrPort()
	if protocol == "udp" {
		r.Error = r.udp(ctx, exit, epoch, proxy, auth, req)
	} else {
		r.Error = r.tcp(ctx, exit, epoch, proxy, auth, req)
	}
	l.Close()
	if r.Error != "" {
		cancel()
	}
	var result outcome
	select {
	case result = <-done:
	case <-ctx.Done():
		if r.Error == "" {
			r.Error = "timeout"
		}
		return r
	}
	if r.Error != "" {
		return r
	}
	if protocol == "tcp" && (result.err != nil || len(result.stats.Paths) != len(exit.Sources) ||
		!req.upload() && result.stats.Received != uint64(r.Bytes) ||
		req.upload() && (result.stats.Sent != uint64(r.Bytes) || result.stats.Received != uint64(req.receiptSize()))) {
		r.Error = "tcp_close_or_accounting"
		return r
	}
	// Normal UDP shutdown is the EOF on the local ASSOCIATE control socket.
	// A quota cutoff or remote close must not look like ordinary packet loss.
	if protocol == "udp" && result.err != nil && !errors.Is(result.err, io.EOF) {
		r.Error = "udp_association_closed"
	}
	var total uint64
	for i, src := range exit.Sources {
		label := group
		if group == "both" {
			label = []string{"wired", "wifi"}[i]
		}
		var n uint64
		if protocol == "tcp" {
			path := result.stats.Paths[i]
			n = path.Received
			if req.upload() {
				n = path.Delivered
			}
			switch {
			case path.Generation > 1:
				r.Carriers[label] = "reconnected"
			case path.Generation == 0:
				r.Carriers[label] = "offline"
			case path.QUICReceived > 0 || path.QUICSent > 0:
				r.Carriers[label] = "quic"
			default:
				r.Carriers[label] = "tls"
			}
		} else {
			r.Carriers[label] = "quic"
			// No periodic sampler is running. A synthetic one-second
			// interval exposes the exact counter delta in bits.
			if req.upload() {
				n = r.Paths[label]
			} else {
				n = exit.Options.Live.Sample(i, src.Index, epoch.Add(time.Second)).DownBPS / 8
			}
		}
		r.Paths[label] = n
		total += n
		if n == 0 && exit.Options.BondingMode != "failover" {
			r.Error = "empty_path"
		}
	}
	if total != uint64(r.Bytes+r.Duplicate*wanBlock) {
		r.Error = "app_path_mismatch"
	}
	return r
}

func (r *wanResult) tcp(ctx context.Context, exit remoteclient.Exit, epoch time.Time, proxy netip.AddrPort, auth remoteclient.Credentials, req wanRequest) string {
	c, err := remoteclient.DialSOCKS(ctx, proxy, wanLabel, auth)
	if err != nil {
		return "tcp_connect"
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	if !wanReady(ctx, exit, epoch) {
		return "path_not_ready"
	}
	r.disruption.begin()
	if req.upload() {
		return r.uploadTCP(c, req)
	}
	start := time.Now()
	if _, err := c.Write(req[:]); err != nil || c.CloseWrite() != nil {
		return "tcp_request"
	}
	sample, err := wanReadTCP(c, req, start)
	r.Bytes = sample.count
	r.measure(sample.elapsed)
	if errors.Is(err, errWANContent) {
		return "tcp_integrity"
	}
	if err != nil {
		return "tcp_early_close"
	}
	var extra [1]byte
	if n, err := c.Read(extra[:]); n != 0 || err != io.EOF {
		return "tcp_integrity"
	}
	r.tcpWindows(sample.boundaries, sample.elapsed)
	r.MaxGapMS = sample.gap.Seconds() * 1000
	return ""
}

// Keep one authenticated UDP ASSOCIATE open for this entire run. Only the
// SOCKS control socket and a single application UDP socket are used locally.
func wanAssociate(ctx context.Context, proxy netip.AddrPort, auth remoteclient.Credentials) (net.Conn, *net.UDPConn, error) {
	c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", proxy.String())
	if err != nil {
		return nil, nil, err
	}
	fail := func() (net.Conn, *net.UDPConn, error) { c.Close(); return nil, nil, errors.New("association failed") }
	d, _ := ctx.Deadline()
	c.SetDeadline(minTimeWAN(d, time.Now().Add(8*time.Second)))
	request := []byte{5, 1, 2, 1, byte(len(auth.User))}
	request = append(request, auth.User...)
	request = append(request, byte(len(auth.Password)))
	request = append(request, auth.Password...)
	request = append(request, 5, 3, 0, 1, 0, 0, 0, 0, 0, 0)
	if _, err := c.Write(request); err != nil {
		return fail()
	}
	var reply [14]byte
	if _, err := io.ReadFull(c, reply[:]); err != nil || !bytes.Equal(reply[:8], []byte{5, 2, 1, 0, 5, 0, 0, 1}) {
		return fail()
	}
	bound := netip.AddrPortFrom(netip.AddrFrom4([4]byte(reply[8:12])), binary.BigEndian.Uint16(reply[12:]))
	if !bound.Addr().IsLoopback() || bound.Port() == 0 {
		return fail()
	}
	sock, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(bound))
	if err != nil {
		return fail()
	}
	sock.SetReadBuffer(4 << 20)
	return c, sock, nil
}

func minTimeWAN(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (r *wanResult) udp(ctx context.Context, exit remoteclient.Exit, epoch time.Time, proxy netip.AddrPort, auth remoteclient.Credentials, req wanRequest) string {
	c, sock, err := wanAssociate(ctx, proxy, auth)
	if err != nil {
		return "udp_associate"
	}
	defer c.Close()
	defer sock.Close()
	if !wanReady(ctx, exit, epoch) {
		return "path_not_ready"
	}
	r.disruption.begin()
	if req.upload() {
		return r.uploadUDP(ctx, sock, req)
	}
	hdr := udpRequest(wanLabel, nil)
	expected := sha3.SumSHAKE256(req[:], wanBlock-4)
	seen := make([]bool, req.blocks())
	r.QuarterPackets = make([]int, 4)
	d, _ := ctx.Deadline()
	nominal := req.duration(len(seen))
	var first, last time.Time
	var buf [wanBlock + 11]byte
	// Only retry the tiny start signal before any packet is seen. The
	// origin accepts it once, even if multiple copies reach the relay.
	attempts := 0
	for r.Unique < len(seen) {
		if first.IsZero() {
			attempts++
			sock.SetDeadline(minTimeWAN(d, time.Now().Add(1500*time.Millisecond)))
			if _, err := sock.Write(udpRequest(wanLabel, req[:])); err != nil {
				return "udp_request"
			}
		}
		n, err := sock.Read(buf[:])
		if err != nil {
			if x, ok := err.(net.Error); ok && x.Timeout() && ctx.Err() == nil {
				if !first.IsZero() {
					break
				}
				if attempts < 3 {
					continue
				}
			}
			return "udp_receive"
		}
		now := time.Now()
		if n != wanBlock+10 || !bytes.Equal(buf[:10], hdr) || !bytes.Equal(buf[14:n], expected) {
			return "udp_integrity"
		}
		seq := binary.BigEndian.Uint32(buf[10:])
		if seq >= uint32(len(seen)) {
			return "udp_sequence"
		}
		if seen[seq] {
			r.Duplicate++
			continue
		}
		if first.IsZero() {
			first = now
			// Wait for stragglers, excluding the quiet tail from goodput.
			sock.SetReadDeadline(minTimeWAN(d, first.Add(nominal+2*time.Second)))
		}
		if !last.IsZero() {
			r.MaxGapMS = max(r.MaxGapMS, now.Sub(last).Seconds()*1000)
		}
		last = now
		r.QuarterPackets[int(seq)*4/len(seen)]++
		seen[seq] = true
		r.Unique++
	}
	r.Bytes = r.Unique * wanBlock
	r.Loss = float64(len(seen)-r.Unique) * 100 / float64(len(seen))
	r.ReceiveSeconds = last.Sub(first).Seconds()
	// Don't overstate goodput if packets at either edge were dropped.
	r.measure(max(nominal, last.Sub(first)+req.duration(1)))
	return ""
}
