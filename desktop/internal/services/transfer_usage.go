package services

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"io"
	"net/http"
	"time"
)

// Count payload at the body boundary, including probes, failed blocks and
// retries. Counting file offsets would underreport the paid network traffic.
type meteredTransport struct {
	*http.Transport
	book *usageBook
	link config.LocalLink
}

func (m *meteredTransport) record(n int64, check bool) error {
	b := m.book
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.loadLocked(); err != nil {
		return err
	}
	u := b.data[m.link.ID]
	u.roll(time.Now())
	if check && (m.link.Daily > 0 && u.DayBytes >= int64(m.link.Daily)<<20 || m.link.Monthly > 0 && u.MonthBytes >= int64(m.link.Monthly)<<20) {
		return transferError("所选网卡已达到用量上限")
	}
	if n > 0 {
		u.add(n)
		b.data[m.link.ID] = u
		b.dirty = true
	}
	return b.saveLocked(false)
}
func (m *meteredTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := m.record(0, true); err != nil {
		return nil, err
	}
	resp, err := m.Transport.RoundTrip(r)
	if err == nil {
		resp.Body = &meteredBody{resp.Body, m}
	}
	return resp, err
}

type meteredBody struct {
	io.ReadCloser
	meter *meteredTransport
}

func (b *meteredBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		if e := b.meter.record(int64(n), false); e != nil {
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
				clients[i].Transport = &meteredTransport{clients[i].Transport.(*http.Transport), s.usage, l}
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
