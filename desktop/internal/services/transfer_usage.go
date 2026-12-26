package services

import (
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// Count payload at the body boundary, including probes, failed blocks and
// retries. Counting file offsets would underreport the paid network traffic.
type meteredTransport struct {
	*http.Transport
	book    *usageBook
	link    config.LocalLink
	pending int64 // Reserved but unread payload, guarded by book.mu.
}

const errRangeLimit transferError = "这条线路的剩余额度不足以接收本次分段"
const errFileLimit transferError = "这条线路的剩余额度不足以接收整个文件"

// The planner may check several paths. The body owner must claim the
// allowance again because another request may have taken the last block.
func (m *meteredTransport) admit(want int64, reserve bool) error {
	b := m.book
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.loadLocked(); err != nil {
		return err
	}
	u := b.data[m.link.ID]
	u.roll(time.Now())
	required := max(want, 1)
	if m.link.Daily > 0 && required > (int64(m.link.Daily)<<20)-u.DayBytes-m.pending ||
		m.link.Monthly > 0 && required > (int64(m.link.Monthly)<<20)-u.MonthBytes-m.pending {
		if want > 0 {
			return errRangeLimit
		}
		return transferError("所选网卡已达到用量上限")
	}
	if reserve {
		if err := b.saveLocked(false); err != nil {
			return err
		}
		m.pending += want
	}
	return nil
}

func (m *meteredTransport) limited() bool {
	return m.link.Daily > 0 || m.link.Monthly > 0
}

// A server can ignore a 0-0 probe and send a whole file. Its length
// becomes known only after headers, before we consume the response body.
func (m *meteredTransport) admitFile(size int64, reserve bool) error {
	if !m.limited() || size <= 0 {
		return nil
	}
	if err := m.admit(size, reserve); err != nil {
		if err == errRangeLimit {
			return errFileLimit
		}
		return err
	}
	return nil
}

func (m *meteredTransport) record(n int64, body *meteredBody) error {
	b := m.book
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.loadLocked(); err != nil {
		return err
	}
	// Convert reserved bytes into real usage under the same lock. Rolling
	// the day or month must not discard outstanding requests.
	if body != nil {
		consumed := min(n, body.left)
		body.left -= consumed
		m.pending -= consumed
	}
	u := b.data[m.link.ID]
	u.roll(time.Now())
	u.add(n)
	b.data[m.link.ID] = u
	b.dirty = true
	return b.saveLocked(false)
}

func (m *meteredTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	body := &meteredBody{meter: m}
	if m.limited() && r.Header.Get("If-Range") != "" {
		// All If-Range requests here are single ranges made by requestTransfer.
		var start, end int64
		if n, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil || n != 2 || start < 0 || end < start || end-start >= downloadBlock {
			return nil, transferError("无效的计量分段")
		}
		body.left = end - start + 1
	}
	if err := m.admit(body.left, true); err != nil {
		return nil, err
	}
	resp, err := m.Transport.RoundTrip(r)
	if err == nil {
		body.ReadCloser = resp.Body
		resp.Body = body
	} else {
		body.release()
	}
	return resp, err
}

type meteredBody struct {
	io.ReadCloser
	meter *meteredTransport
	left  int64
}

func (b *meteredBody) release() {
	m := b.meter
	m.book.mu.Lock()
	m.pending -= b.left
	b.left = 0
	m.book.mu.Unlock()
}

func (b *meteredBody) Close() error {
	defer b.release()
	return b.ReadCloser.Close()
}

func (b *meteredBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		if e := b.meter.record(int64(n), b); e != nil {
			return n, e
		}
	}
	return n, err
}

func (s *DiagnosticsService) meterTransfers(clients []*http.Client, links []AdapterView) func() {
	if s.usage == nil || s.settings == nil {
		return func() {}
	}
	configured := s.settings.UsageLinks()
	for i, a := range links {
		for _, l := range configured {
			if l.ID == a.ID {
				clients[i].Transport = &meteredTransport{Transport: clients[i].Transport.(*http.Transport), book: s.usage, link: l}
			}
		}
	}
	return func() {
		s.usage.mu.Lock()
		defer s.usage.mu.Unlock()
		if err := s.usage.saveLocked(true); err != nil && s.logs != nil {
			s.logs.RecordEvent("usage", "save_failed", nil)
		}
	}
}
