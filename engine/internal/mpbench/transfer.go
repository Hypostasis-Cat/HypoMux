// Package mpbench exercises one application TCP connection against one
// independent loopback TCP target behind the authenticated QUIC relay.
package mpbench

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	prng "math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// Service is a documentation address. Neither end ever dials this address.
var Service = netip.MustParseAddrPort("192.0.2.1:7443")

const maxTransfer = 2 << 30

type Request struct {
	Up, Down        uint64
	Warmup, Measure time.Duration
}

func (r Request) Validate() error {
	if r.Up > maxTransfer || r.Down > maxTransfer || r.Up+r.Down == 0 || r.Warmup < 0 || r.Warmup > time.Minute || r.Measure < 0 || r.Measure > 15*time.Minute {
		return errors.New("invalid test size or measurement interval")
	}
	return nil
}

type header struct {
	Magic           [4]byte
	Nonce           [16]byte
	Up, Down        uint64
	Warmup, Measure int64
}
type sample struct {
	Digest          [32]byte
	Elapsed, MaxGap int64
	Measured        uint64
}
type receipt struct {
	Nonce    [16]byte
	Accept   uint64
	Upload   sample
	DownHash [32]byte
}

var magic = [4]byte{'H', 'M', 'B', 1}
var order = binary.BigEndian

type Measurement struct {
	Bytes    uint64  `json:"bytes"`
	SHA256   string  `json:"sha256"`
	Measured uint64  `json:"measured_bytes"`
	Seconds  float64 `json:"seconds"`
	Mbps     float64 `json:"mbps"`
	MaxGapMS float64 `json:"max_gap_ms"`
}
type Transfer struct {
	Test     string       `json:"test"`
	Accept   uint64       `json:"accept_sequence"`
	Upload   *Measurement `json:"upload,omitempty"`
	Download *Measurement `json:"download,omitempty"`
}

func measure(s sample, size uint64, h header) (*Measurement, error) {
	if size == 0 {
		return nil, nil
	}
	duration := s.Elapsed - h.Warmup
	if h.Measure > 0 {
		if duration < h.Measure {
			return nil, fmt.Errorf("payload ended before measurement window (%.3f s)", float64(duration)/1e9)
		}
		duration = h.Measure
	}
	if s.Measured == 0 || duration <= 0 || s.Measured > size {
		return nil, errors.New("insufficient measurement samples")
	}
	seconds := time.Duration(duration).Seconds()
	return &Measurement{Bytes: size, SHA256: hex.EncodeToString(s.Digest[:]), Measured: s.Measured,
		Seconds: seconds, Mbps: float64(s.Measured) * 8 / 1e6 / seconds, MaxGapMS: float64(s.MaxGap) / 1e6}, nil
}

// Generate independent deterministic payloads per run and direction.
// Only test bytes are put on the wire. No application data is sampled.
func send(w io.Writer, size uint64, h header, dir byte) ([32]byte, error) {
	var seed [32]byte
	copy(seed[:], h.Nonce[:])
	seed[16] = dir
	g := prng.NewChaCha8(seed)
	digest := sha256.New()
	_, err := io.CopyN(io.MultiWriter(w, digest), g, int64(size))
	return [32]byte(digest.Sum(nil)), err
}

// The receiver owns the goodput clock. Exclude the first read when timing
// a long run so connection setup and a pre-buffered burst are not credited.
func receive(r io.Reader, size uint64, h header) (sample, error) {
	var s sample
	digest := sha256.New()
	var buf [32 << 10]byte
	start := time.Now()
	previous := start
	for remaining := size; remaining > 0; {
		n, err := r.Read(buf[:min(uint64(len(buf)), remaining)])
		now := time.Now()
		if n > 0 {
			firstTimed := remaining == size && (h.Warmup > 0 || h.Measure > 0)
			if firstTimed {
				start = now
			}
			if remaining != size {
				s.MaxGap = max(s.MaxGap, int64(now.Sub(previous)))
			}
			previous = now
			s.Elapsed = int64(now.Sub(start))
			if !firstTimed && s.Elapsed >= h.Warmup && (h.Measure == 0 || s.Elapsed < h.Warmup+h.Measure) {
				s.Measured += uint64(n)
			}
			digest.Write(buf[:n])
			remaining -= uint64(n)
		}
		if err != nil && remaining != 0 {
			return s, err
		}
		if n == 0 && err == nil {
			return s, io.ErrNoProgress
		}
	}
	s.Digest = [32]byte(digest.Sum(nil))
	if s.Elapsed == 0 && size > 0 {
		s.Elapsed = 1
	}
	return s, nil
}

func expectEOF(c net.Conn) error {
	var one [1]byte
	n, err := c.Read(one[:])
	if n != 0 || !errors.Is(err, io.EOF) {
		return errors.New("missing half-close or excess data")
	}
	return nil
}

func transfer(h header, resp receipt, down sample) (Transfer, error) {
	info := Transfer{Test: hex.EncodeToString(h.Nonce[:]), Accept: resp.Accept}
	var err error
	if info.Upload, err = measure(resp.Upload, h.Up, h); err != nil {
		return info, err
	}
	if info.Download, err = measure(down, h.Down, h); err != nil {
		return info, err
	}
	return info, nil
}

// Application never redials. The receipt follows the target's last byte
// and is sent only after it has consumed the upload and observed EOF.
func Application(ctx context.Context, c *net.TCPConn, r Request) (Transfer, error) {
	if err := r.Validate(); err != nil {
		return Transfer{}, err
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	h := header{Magic: magic, Up: r.Up, Down: r.Down, Warmup: int64(r.Warmup), Measure: int64(r.Measure)}
	rand.Read(h.Nonce[:])
	if err := binary.Write(c, order, h); err != nil {
		return Transfer{}, err
	}
	type result struct {
		hash [32]byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		hash, err := send(c, h.Up, h, 0)
		if err == nil {
			err = c.CloseWrite()
		}
		if err != nil {
			c.Close()
		}
		done <- result{hash, err}
	}()
	down, err := receive(c, h.Down, h)
	var response receipt
	if err == nil {
		err = binary.Read(c, order, &response)
	}
	if err == nil {
		err = expectEOF(c)
	}
	if err != nil {
		c.Close()
	}
	up := <-done
	if err != nil {
		return Transfer{}, err
	}
	if up.err != nil {
		return Transfer{}, up.err
	}
	if response.Nonce != h.Nonce || response.Accept == 0 || response.Upload.Digest != up.hash || response.DownHash != down.Digest {
		return Transfer{}, errors.New("test ID or end-to-end checksum mismatch")
	}
	return transfer(h, response, down)
}

type Acceptance struct {
	Sequence uint64 `json:"accept_sequence"`
	Test     string `json:"test"`
	Up       uint64 `json:"upload_bytes"`
	Down     uint64 `json:"download_bytes"`
	OK       bool   `json:"ok"`
}

// Target is a separate TCP listener with independent accept and byte
// counters. The operator's total byte limit is reserved before transfer.
type Target struct {
	listener      *net.TCPListener
	budget        uint64
	used, accepts atomic.Uint64
	Record        func(Acceptance)
}

func ListenTarget(budget uint64) (*Target, error) {
	if budget == 0 {
		return nil, errors.New("positive test budget required")
	}
	l, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, err
	}
	return &Target{listener: l, budget: budget}, nil
}
func (t *Target) Addr() netip.AddrPort { return t.listener.Addr().(*net.TCPAddr).AddrPort() }
func (t *Target) Close()               { _ = t.listener.Close() }
func (t *Target) Count() uint64        { return t.accepts.Load() }
func (t *Target) Reserved() uint64     { return t.used.Load() }
func (t *Target) reserve(n uint64) bool {
	for {
		old := t.used.Load()
		if n > t.budget-old {
			return false
		}
		if t.used.CompareAndSwap(old, old+n) {
			return true
		}
	}
}

func (t *Target) Serve(ctx context.Context) error {
	stop := context.AfterFunc(ctx, t.Close)
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	slots := make(chan struct{}, 8)
	for {
		c, err := t.listener.AcceptTCP()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		seq := t.accepts.Add(1)
		select {
		case slots <- struct{}{}:
			wg.Go(func() {
				defer func() { <-slots }()
				defer c.Close()
				stop := context.AfterFunc(ctx, func() { c.Close() })
				defer stop()
				a := t.run(c, seq)
				if t.Record != nil {
					t.Record(a)
				}
			})
		default:
			c.Close()
		}
	}
}

func (t *Target) run(c *net.TCPConn, seq uint64) Acceptance {
	a := Acceptance{Sequence: seq}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	var h header
	if binary.Read(c, order, &h) != nil || h.Magic != magic {
		return a
	}
	a.Test, a.Up, a.Down = hex.EncodeToString(h.Nonce[:]), h.Up, h.Down
	r := Request{Up: h.Up, Down: h.Down, Warmup: time.Duration(h.Warmup), Measure: time.Duration(h.Measure)}
	if r.Validate() != nil || !t.reserve(h.Up+h.Down) {
		return a
	}
	_ = c.SetDeadline(time.Now().Add(20 * time.Minute))
	resp := receipt{Nonce: h.Nonce, Accept: seq}
	done := make(chan error, 1)
	go func() {
		hash, err := send(c, h.Down, h, 1)
		resp.DownHash = hash
		if err != nil {
			c.Close()
		}
		done <- err
	}()
	up, err := receive(c, h.Up, h)
	if err == nil {
		err = expectEOF(c)
	}
	if err != nil {
		c.Close()
	}
	if sendErr := <-done; err != nil || sendErr != nil {
		return a
	}
	resp.Upload = up
	a.OK = binary.Write(c, order, resp) == nil && c.CloseWrite() == nil
	return a
}
