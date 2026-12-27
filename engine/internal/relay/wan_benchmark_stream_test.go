//go:build wanbenchmark

package relay

import (
	"bytes"
	"crypto/sha3"
	"errors"
	"io"
	"time"
)

// A transfer retains only one chunk per endpoint, plus one comparison
// buffer at the receiver. The generator is continuous across chunk boundaries.
const wanChunk = 32 << 10

var errWANContent = errors.New("unexpected TCP test payload")

func wanSendTCP(dst io.Writer, req wanRequest) error {
	stream := sha3.NewSHAKE256()
	stream.Write(req[:])
	var buf [wanChunk]byte
	prefix := 0
	if req.upload() {
		prefix = copy(buf[:], req[:])
	}
	for left := req.blocks() * wanBlock; left > 0; {
		n := min(left, len(buf))
		if _, err := io.ReadFull(stream, buf[prefix:n]); err != nil {
			return err
		}
		if m, err := dst.Write(buf[:n]); err != nil {
			return err
		} else if m != n {
			return io.ErrShortWrite
		}
		left -= n
		prefix = 0
	}
	return nil
}

type wanTCPSample struct {
	gap        time.Duration
	count      int
	elapsed    time.Duration
	boundaries [3]time.Duration
}

func wanReadTCP(src io.Reader, req wanRequest, start time.Time) (wanTCPSample, error) {
	var s wanTCPSample
	expected := sha3.NewSHAKE256()
	expected.Write(req[:])
	// The server already consumed the upload's in-band request marker.
	if req.upload() {
		s.count = len(req)
	}
	var buf, want [wanChunk]byte
	size := req.blocks() * wanBlock
	for q := 1; q <= 4; q++ {
		end := q * size / 4
		for s.count < end {
			n := min(end-s.count, len(buf))
			m, err := io.ReadFull(src, buf[:n])
			s.count += m
			now := time.Since(start)
			if s.elapsed != 0 {
				s.gap = max(s.gap, now-s.elapsed)
			}
			s.elapsed = now
			if err != nil {
				return s, err
			}
			if _, err := io.ReadFull(expected, want[:n]); err != nil {
				return s, err
			}
			if !bytes.Equal(buf[:n], want[:n]) {
				return s, errWANContent
			}
		}
		if q < 4 {
			s.boundaries[q-1] = s.elapsed
		}
	}
	return s, nil
}

// Consecutive equal-byte windows, measured at the receiver. An older
// receipt can have all-zero boundaries; still accept its verified total.
func (r *wanResult) tcpWindows(t [3]time.Duration, elapsed time.Duration) {
	if r.Requested < 8<<20 || t[0] <= 0 || t[1] <= t[0] || t[2] <= t[1] || elapsed <= t[2] {
		return
	}
	var prev time.Duration
	for _, end := range []time.Duration{t[0], t[1], t[2], elapsed} {
		r.QuarterMbps = append(r.QuarterMbps, float64(r.Requested/4)*8/1e6/(end-prev).Seconds())
		prev = end
	}
	r.SecondHalfMbps = float64(r.Requested/2) * 8 / 1e6 / (elapsed - t[1]).Seconds()
}
