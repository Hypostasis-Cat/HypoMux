package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type transferMeta struct {
	url, etag string
	size      int64
}

// A different representation on a secondary path may be isolated.
// The probing path remains authoritative for this one download.
const errOtherCopy transferError = "这条线路返回了网页或其他文件版本"

func requestTransfer(ctx context.Context, c *http.Client, m transferMeta, start, end int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-cache")
	if end >= 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		if m.etag != "" {
			req.Header.Set("If-Range", m.etag)
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if enc := resp.Header.Get("Content-Encoding"); len(resp.Header.Values("Content-Encoding")) > 1 || enc != "" && !strings.EqualFold(enc, "identity") || len(resp.Header.Values("Content-Type")) > 1 {
		resp.Body.Close()
		return nil, transferError("链接返回压缩内容或重复的响应头，请使用文件直链")
	}
	// A 200 response may be reused as the complete file, including when the
	// server ignored a one-byte probe. Never publish an ambiguous partial body.
	if resp.StatusCode == http.StatusOK && len(resp.Header.Values("Content-Range")) != 0 {
		resp.Body.Close()
		return nil, transferError("整文件响应包含分段范围，已停止下载")
	}
	if strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
		resp.Body.Close()
		tags := resp.Header.Values("ETag")
		if end >= 0 && strongTransferTag(m.etag) && resp.StatusCode == http.StatusOK &&
			(len(tags) == 0 || len(tags) == 1 && strongTransferTag(tags[0])) {
			return nil, errOtherCopy
		}
		return nil, transferError("链接返回网页，请使用文件直链")
	}
	return resp, nil
}

func probeTransfer(ctx context.Context, c *http.Client, address string) (transferMeta, error) {
	var p transferProbe
	defer p.close()
	return p.request(ctx, c, address)
}

func (p *transferProbe) request(ctx context.Context, c *http.Client, address string) (transferMeta, error) {
	m := transferMeta{url: address, size: -1}
	if p.stop == nil {
		ctx, p.stop = context.WithCancel(ctx)
	}
	timer := time.AfterFunc(20*time.Second, p.stop)
	defer func() {
		if p.full == nil {
			timer.Stop()
			p.stop()
		}
	}()
	resp, err := requestTransfer(ctx, c, m, 0, 0)
	if err != nil {
		return m, err
	}
	// A server ignoring Range already returned the whole file. Hand its
	// body to the single-link path instead of replaying a one-use URL.
	if resp.StatusCode == http.StatusOK && resp.ContentLength >= 0 && timer.Stop() {
		m.size = resp.ContentLength
		p.full = resp
		return m, nil
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return m, transferError("文件长度不明或探测超时")
	case http.StatusPartialContent:
		cr := resp.Header.Get("Content-Range")
		raw, ok := strings.CutPrefix(cr, "bytes 0-0/")
		n, err := strconv.ParseInt(raw, 10, 64)
		if len(resp.Header.Values("Content-Range")) != 1 || !ok || err != nil || n <= 0 || raw != strconv.FormatInt(n, 10) || (resp.ContentLength >= 0 && resp.ContentLength != 1) {
			return m, transferError("无效的文件范围")
		}
		m.size = n
		tag := resp.Header.Get("ETag")
		if len(resp.Header.Values("ETag")) == 1 && strongTransferTag(tag) {
			m.etag = tag
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 2))
		if err != nil {
			return m, err
		}
		if len(data) != 1 {
			return m, transferError("无效的文件范围")
		}
		return m, nil
	default:
		return m, transferError("请使用无需重定向或登录的文件直链")
	}
}

func strongTransferTag(tag string) bool {
	if len(tag) < 2 || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return false
	}
	for i := 1; i < len(tag)-1; i++ {
		if b := tag[i]; b < 0x21 || b == '"' || b == 0x7f {
			return false
		}
	}
	return true
}

func (t *localTransfers) single(ctx context.Context, c *http.Client, m transferMeta, file io.Writer) error {
	if meter, ok := c.Transport.(*meteredTransport); ok {
		if err := meter.admitFile(m.size, false); err != nil {
			return err
		}
	}
	resp, err := requestTransfer(ctx, c, m, 0, -1)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return t.writeSingle(resp, m, file)
}

func (t *localTransfers) writeSingle(resp *http.Response, m transferMeta, file io.Writer) error {
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 0 || (m.size >= 0 && resp.ContentLength != m.size) {
		return transferError("文件长度不明或内容已变化")
	}
	if body, ok := resp.Body.(*meteredBody); ok && body.meter.limited() {
		if err := body.meter.admitFile(resp.ContentLength, true); err != nil {
			return err
		}
		body.left = resp.ContentLength
	}
	t.update(func(s *TransferStatus) { s.Total = resp.ContentLength })
	buf := make([]byte, 128<<10)
	var total int64
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if written, writeErr := file.Write(buf[:n]); writeErr != nil {
				return writeErr
			} else if written != n {
				return io.ErrShortWrite
			}
			total += int64(n)
			t.update(func(s *TransferStatus) { s.Downloaded = total })
		}
		if errors.Is(err, io.EOF) {
			if total != resp.ContentLength {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func readBlock(ctx context.Context, c *http.Client, m transferMeta, start int64, buf []byte, progress *rangeAttempt) (int, error) {
	end := start + int64(len(buf)) - 1
	req, stop := context.WithTimeout(ctx, 45*time.Second)
	defer stop()
	resp, err := requestTransfer(req, c, m, start, end)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	tag := resp.Header.Get("ETag")
	sameRange := len(resp.Header.Values("Content-Range")) == 1 &&
		resp.Header.Get("Content-Range") == fmt.Sprintf("bytes %d-%d/%d", start, end, m.size) && resp.ContentLength == int64(len(buf))
	if strongTransferTag(m.etag) && len(resp.Header.Values("ETag")) == 1 && strongTransferTag(tag) && tag != m.etag &&
		(resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent && sameRange) {
		return 0, errOtherCopy
	}
	if resp.StatusCode != http.StatusPartialContent || !strongTransferTag(m.etag) ||
		len(resp.Header.Values("ETag")) != 1 || tag != m.etag || !sameRange {
		return 0, transferError("分段版本、长度或范围不一致，已停止拼接")
	}
	total := 0
	for total < len(buf) {
		n, err := resp.Body.Read(buf[total:])
		total += n
		if n > 0 && progress != nil {
			progress.advance(total)
		}
		if err == io.EOF {
			if total == len(buf) {
				break
			}
			return total, io.ErrUnexpectedEOF
		}
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

const rangeWorkers = 8

// A worker owns a whole checkpoint until it has committed a single WriteAt.
// The downloader may change HTTP ranges inside it. Comparisons use a fixed
// number of requests and never use the download planner.
func (t *localTransfers) ranges(parent context.Context, clients []*http.Client, m transferMeta, dst io.WriterAt, size, block int64, retry bool) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	if len(clients) == 0 || size <= 0 || block <= 0 || size > m.size {
		return transferError("无效的下载范围或网卡")
	}
	var next, completed atomic.Int64
	total := (size-1)/block + 1
	workers := min(int64(rangeWorkers), total)
	next.Store(workers)
	var plan *rangePlan
	if retry && len(clients) > 1 {
		plan = newRangePlan(t, clients, size, &completed)
		monitor, stop := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			plan.watch(monitor)
		}()
		defer func() { stop(); <-stopped }()
	}
	var wg sync.WaitGroup
	for i := range int(workers) {
		wg.Go(func() {
			buf := make([]byte, block)
			for id := int64(i); id < total; id = next.Add(1) - 1 {
				if t.wait(ctx) != nil {
					return
				}
				start := id * block
				part := buf[:min(block, size-start)]
				if saved, ok := dst.(*checkpoint); ok && saved.has(start, part) {
					n := int64(len(part))
					completed.Add(n)
					t.update(func(s *TransferStatus) { s.Downloaded += n; s.Resumed += n })
					continue
				}
				var err error
				if plan != nil {
					err = plan.fetch(ctx, i, m, start, part)
				} else {
					_, err = readBlock(ctx, clients[i%len(clients)], m, start, part, nil)
				}
				if err != nil {
					cancel(err)
					return
				}
				if ctx.Err() != nil {
					return
				}
				if dst != nil {
					n, e := dst.WriteAt(part, start)
					if e != nil {
						cancel(e)
						return
					}
					if n != len(part) {
						cancel(io.ErrShortWrite)
						return
					}
				}
				completed.Add(int64(len(part)))
				t.update(func(s *TransferStatus) { s.Downloaded += int64(len(part)) })
			}
		})
	}
	wg.Wait()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if completed.Load() != size {
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (t *localTransfers) compareLinks(ctx context.Context, clients []*http.Client, links []AdapterView, m transferMeta, check func() error) error {
	const size int64 = 8 << 20
	if m.etag == "" || m.size < size {
		return transferError("对照需要支持分段、强 ETag 且至少 8 MiB 的直链")
	}
	t.update(func(s *TransferStatus) { s.Total = size * 2 * int64(len(clients)+1) })
	rates := make([]TransferRate, len(clients)+1)
	var ratios [2]float64
	var winners [2]string
	stable := true
	for round := range 2 {
		fastest, aggregate := 0.0, 0.0
		for k := range rates {
			i := k
			if round == 1 {
				i = len(clients) - k
			}
			group := clients
			if i < len(clients) {
				group = clients[i : i+1]
				rates[i].Name = links[i].Name
			} else {
				rates[i].Aggregate = true
			}
			if err := check(); err != nil {
				return err
			}
			for _, c := range clients {
				c.CloseIdleConnections()
			}
			start := time.Now()
			if err := t.ranges(ctx, group, m, nil, size, 512<<10, false); err != nil {
				return err
			}
			speed := float64(size) / time.Since(start).Seconds()
			if i < len(clients) {
				if speed > fastest {
					fastest, winners[round] = speed, links[i].ID
				} else if speed == fastest {
					winners[round] = ""
				}
			} else {
				aggregate = speed
			}
			if round == 1 && (speed > rates[i].BPS*2*1.5 || speed < rates[i].BPS*2/1.5) {
				stable = false
			}
			rates[i].BPS += speed / 2
		}
		ratios[round] = aggregate / fastest
	}
	if err := check(); err != nil {
		return err
	}
	t.update(func(s *TransferStatus) {
		s.Results = rates
		s.FastestID = fasterSingleLink(links, winners, ratios, stable)
		if stable {
			gain := (ratios[0]+ratios[1])/2 - 1
			s.Gain = &gain
		}
	})
	return nil
}

// A short comparison is a hint, never authorization to change the path.
// Require a clear loss in both orders, against the same interface.
func fasterSingleLink(links []AdapterView, winners [2]string, ratios [2]float64, stable bool) string {
	if stable && winners[0] == winners[1] && ratios[0] > 0 && ratios[1] > 0 &&
		ratios[0] <= .85 && ratios[1] <= .85 {
		// An IPv6-only peer forces a dual-stack link to test over IPv6.
		// On its own that link would default to unmeasured IPv4.
		for i, link := range links {
			if link.ID == winners[0] && transferUsesIPv6(links[i:i+1]) == transferUsesIPv6(links) {
				return link.ID
			}
		}
	}
	return ""
}
