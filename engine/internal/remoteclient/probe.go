package remoteclient

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"net/netip"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// Kbps is effective round-trip payload throughput of a small sample,
// including its own RTT. It is not an estimate of sustained download speed.
type ProbeResult struct {
	Transport string `json:"transport"`
	RTTMS     int64  `json:"rtt_ms"`
	Kbps      int64  `json:"kbps"`
	QUICReady bool   `json:"quic_ready,omitempty"`
}

// DualProbe is a probe-only marker. It cannot encode an OPEN destination.
func DualProbe() netip.AddrPort { return netip.AddrPortFrom(netip.IPv6Unspecified(), 0) }

// Probe authenticates both endpoints, confirms the exact target grant, and
// echoes one fixed-size sample per candidate. It never sends HELLO or OPEN.
func Probe(ctx context.Context, src carrier.Source, node netip.AddrPort, identity *tls.Config, transport string, target netip.AddrPort) (ProbeResult, error) {
	if (target != (netip.AddrPort{}) && target != DualProbe() && wire.Target(target) == nil) || (!carrier.ValidTransport(transport) && transport != Split) {
		return ProbeResult{}, errors.New("invalid transport or probe target")
	}
	result := probePaths(ctx, src, node, identity, transport, target, nil)
	if result.path != nil {
		result.path.Close()
	}
	return result.info, result.err
}

type sample struct {
	path    *carrier.Path
	info    ProbeResult
	elapsed time.Duration
	err     error
}

const choiceTTL = 45 * time.Second

// A loaded exit is immutable. Share only the protocol choice across its
// short-lived connections. Every new socket still verifies the interface,
// authenticates the peer, and obtains authorization for the exact service.
type pathChoices [wire.MaxPaths]struct {
	sync.Mutex
	mode       string
	until      time.Time
	measuring  chan struct{}
	nextReview time.Time
}

func (e Exit) probeTarget() netip.AddrPort {
	if e.DualStack {
		return DualProbe()
	}
	if e.Public {
		return netip.AddrPort{}
	}
	return e.Service
}

func (e Exit) automatic(ctx context.Context, index int) sample {
	measure := func() sample {
		return probePaths(ctx, e.Sources[index], e.Node, e.Identity, carrier.Auto, e.probeTarget(), e.Wrap[index])
	}
	if e.choices == nil {
		return measure()
	}
	entry := &e.choices[index]
	for {
		entry.Lock()
		if time.Now().Before(entry.until) {
			mode, until := entry.mode, entry.until
			entry.Unlock()
			p, err := e.raceDial(ctx, index, mode)
			if err == nil {
				if actual := pathMode(p); actual != mode {
					entry.Lock()
					if entry.until == until {
						entry.mode, entry.until = actual, time.Now().Add(choiceTTL)
					}
					entry.Unlock()
				}
				return sample{path: p}
			}
			if ctx.Err() != nil {
				return sample{err: ctx.Err()}
			}
			entry.Lock()
			if entry.until == until {
				entry.until = time.Time{}
			}
			entry.Unlock()
			return sample{err: err}
		}
		if wait := entry.measuring; wait != nil {
			entry.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return sample{err: ctx.Err()}
			}
		}
		entry.measuring = make(chan struct{})
		entry.Unlock()
		result := measure()
		entry.Lock()
		if result.err == nil && !time.Now().Before(entry.until) {
			entry.mode, entry.until = result.info.Transport, time.Now().Add(choiceTTL)
		}
		close(entry.measuring)
		entry.measuring = nil
		entry.Unlock()
		return result
	}
}

func dial(ctx context.Context, src carrier.Source, node netip.AddrPort, identity *tls.Config, transport string, wrap carrier.WrapSocket) (*carrier.Path, error) {
	switch transport {
	case carrier.TCP, Split:
		return carrier.DialTCP(ctx, src, node, identity)
	case "", carrier.QUIC:
		return carrier.Dial(ctx, src, node, identity, wrap)
	default:
		return nil, errors.New("unsupported path transport")
	}
}

func measure(ctx context.Context, src carrier.Source, node netip.AddrPort, identity *tls.Config, transport string, target netip.AddrPort, wrap carrier.WrapSocket) sample {
	p, err := dial(ctx, src, node, identity, transport, wrap)
	if err != nil {
		return sample{err: err}
	}
	stop := context.AfterFunc(ctx, p.Close)
	result := exchangeSample(ctx, p, target, transport)
	if !stop() || result.err != nil {
		p.Close()
		if result.err == nil {
			result = sample{err: ctx.Err()}
		}
	}
	return result
}

func exchangeSample(ctx context.Context, p *carrier.Path, target netip.AddrPort, transport string) sample {
	deadline, _ := ctx.Deadline()
	if err := p.Deadline(deadline); err != nil {
		return sample{err: err}
	}
	data := make([]byte, wire.ProbeSize)
	rand.Read(data)
	id := max(1, binary.BigEndian.Uint64(data))
	start := time.Now()
	body := wire.Target(target)
	if target == DualProbe() {
		body = make([]byte, 18)
	} else if target == (netip.AddrPort{}) {
		body = make([]byte, 6) // Public profile probe only. Never valid for OPEN.
	}
	if err := (wire.Frame{Kind: wire.Probe, Flow: id, Body: body}).Write(p.Control); err != nil {
		return sample{err: err}
	}
	if _, err := wire.Expect(p.Control, wire.ProbeOK, id); err != nil {
		return sample{err: err}
	}
	rtt := time.Since(start)
	start = time.Now()
	if err := (wire.Frame{Kind: wire.Sample, Flow: id, Body: data}).Write(p.Control); err != nil {
		return sample{err: err}
	}
	echo, err := wire.Expect(p.Control, wire.Sample, id)
	if err != nil {
		return sample{err: err}
	}
	elapsed := max(time.Since(start), time.Microsecond)
	if !bytes.Equal(echo, data) {
		return sample{err: wire.ErrProtocol}
	}
	info := ProbeResult{Transport: transport, QUICReady: !p.TCP() && p.Conn.ConnectionState().SupportsDatagrams.Remote, RTTMS: max(1, rtt.Milliseconds()),
		Kbps: max(1, 2*wire.ProbeSize*8*int64(time.Millisecond)/int64(elapsed))}
	return sample{path: p, info: info, elapsed: elapsed}
}

// Run both authenticated protocols on the same source. Once one finishes,
// allow a short comparison window without waiting for a blocked UDP path.
// TLS is preferred when it carries the sample substantially faster. Within
// the noise margin retain QUIC's independent control and data streams.
func probePaths(parent context.Context, src carrier.Source, node netip.AddrPort, identity *tls.Config, transport string, target netip.AddrPort, wrap carrier.WrapSocket) sample {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	if transport == "" {
		transport = carrier.QUIC
	}
	if transport != carrier.Auto && transport != Split {
		return measure(ctx, src, node, identity, transport, target, wrap)
	}
	results := make(chan sample, 2)
	for _, protocol := range []string{carrier.QUIC, carrier.TCP} {
		go func() {
			results <- measure(ctx, src, node, identity, protocol, target, wrap)
		}()
	}
	first := <-results
	if transport == Split {
		// Report both probes even if TCP is faster. A failed QUIC test
		// should not prevent using this path for TCP.
		second := <-results
		if first.path != nil && !first.path.TCP() || second.path != nil && second.path.TCP() {
			first, second = second, first
		}
		if second.path != nil {
			first.info.QUICReady = second.info.QUICReady
			second.path.Close()
		}
		return first
	}
	if first.err == nil {
		timer := time.AfterFunc(max(200*time.Millisecond, first.elapsed/2), cancel)
		defer timer.Stop()
	}
	second := <-results
	if first.err != nil {
		if second.err != nil {
			return sample{err: errors.Join(first.err, second.err)}
		}
		return second
	}
	if second.err != nil {
		return first
	}
	q, tcp := first, second
	if q.info.Transport == carrier.TCP {
		q, tcp = tcp, q
	}
	if q.elapsed > tcp.elapsed+max(5*time.Millisecond, tcp.elapsed/4) {
		q.path.Close()
		tcp.info.QUICReady = q.info.QUICReady
		return tcp
	}
	tcp.path.Close()
	return q
}
