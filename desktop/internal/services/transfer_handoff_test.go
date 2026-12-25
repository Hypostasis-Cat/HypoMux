package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func transferTestClients(t *testing.T, srv *httptest.Server) ([]*http.Client, *usageBook) {
	t.Helper()
	book := &usageBook{path: filepath.Join(t.TempDir(), "usage.json")}
	clients := make([]*http.Client, 2)
	for i, id := range []string{"first", "second"} {
		m := &meteredTransport{Transport: srv.Client().Transport.(*http.Transport).Clone(), book: book, link: config.LocalLink{ID: id}}
		clients[i] = &http.Client{Transport: m}
		t.Cleanup(clients[i].CloseIdleConnections)
	}
	return clients, book
}

func rangeTestResponse(w http.ResponseWriter, start, end, size int) {
	w.Header().Set("ETag", "\"v1\"")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	w.Header().Set("Content-Length", fmt.Sprint(end-start+1))
	w.WriteHeader(http.StatusPartialContent)
}

// Exercise the real HTTP transport around the former five-second cliff.
// A 1 KiB prefix is too small to keep. It is billed once but never credited
// as a second copy of the same file range.
func TestLocalStalledTail(t *testing.T) {
	if testing.Short() {
		t.Skip("wall-clock HTTP deadlines")
	}
	for _, delay := range []time.Duration{time.Second, 4900 * time.Millisecond, 5100 * time.Millisecond, 6 * time.Second} {
		t.Run(delay.String(), func(t *testing.T) {
			t.Parallel()
			payload := make([]byte, 2*downloadBlock)
			for i := range payload {
				payload[i] = byte(i % 251)
			}
			var first, second atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("If-Range") != "\"v1\"" {
					t.Error("missing validator")
				}
				switch r.Header.Get("Range") {
				case "bytes=0-2097151":
					if first.Add(1) == 1 {
						rangeTestResponse(w, 0, int(downloadBlock)-1, len(payload))
						_, _ = w.Write(payload[:1024])
						w.(http.Flusher).Flush()
						<-r.Context().Done()
						return
					}
				case "bytes=2097152-4194303":
					second.Add(1)
					select {
					case <-time.After(delay):
					case <-r.Context().Done():
						return
					}
				default:
					t.Errorf("unexpected request %s", r.Header.Get("Range"))
					http.Error(w, "unexpected", 400)
					return
				}
				w.Header().Set("ETag", "\"v1\"")
				http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(payload))
			}))
			defer srv.Close()
			cs, book := transferTestClients(t, srv)
			meta := transferMeta{url: srv.URL, etag: "\"v1\"", size: int64(len(payload))}
			f, err := os.CreateTemp(t.TempDir(), "download")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var job localTransfers
			at := time.Now()
			err = job.ranges(ctx, cs, meta, f, meta.size, downloadBlock, true)
			elapsed := time.Since(at)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(f)
			if err != nil || !bytes.Equal(data, payload) || job.status.Downloaded != meta.size || job.status.Handoffs != 1 {
				t.Fatal("incorrect file or progress", job.status, err)
			}
			chargedA, chargedB := book.data["first"].DayBytes, book.data["second"].DayBytes
			if first.Load() != 2 || second.Load() != 1 || chargedA != 1024 || chargedB != meta.size || elapsed < rangeIdle || elapsed >= 10*time.Second {
				t.Fatalf("requests=%d/%d charged=%d/%d elapsed=%s", first.Load(), second.Load(), chargedA, chargedB, elapsed)
			}
			t.Logf("peer=%s elapsed=%s requests=%d+%d billed=%d unique=%d identical=true", delay, elapsed.Round(time.Millisecond), first.Load(), second.Load(), chargedA+chargedB, job.status.Downloaded)
		})
	}
}

func TestLocalSlowTailOnlyMovesUnfinishedBytes(t *testing.T) {
	payload := make([]byte, 2*downloadBlock)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	var requests atomic.Int32
	var suffix atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var start, end int
		if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil || end >= len(payload) {
			http.Error(w, "range", 400)
			return
		}
		rangeTestResponse(w, start, end, len(payload))
		if start == 0 {
			for off := 0; off < int(downloadBlock); off += 32 << 10 {
				if _, err := w.Write(payload[off : off+(32<<10)]); err != nil {
					return
				}
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
					return
				case <-time.After(125 * time.Millisecond):
				}
			}
			return
		}
		if start < int(downloadBlock) {
			suffix.Store(int64(start))
		}
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()
	cs, book := transferTestClients(t, srv)
	meta := transferMeta{url: srv.URL, etag: "\"v1\"", size: int64(len(payload))}
	part, err := openCheckpoint(t.TempDir(), meta)
	if err != nil {
		t.Fatal(err)
	}
	defer part.discard()
	var job localTransfers
	at := time.Now()
	err = job.ranges(t.Context(), cs, meta, part, meta.size, downloadBlock, true)
	elapsed := time.Since(at)
	if err != nil {
		t.Fatal(err)
	}
	if job.status.Handoffs != 1 || requests.Load() != 3 || suffix.Load() < minPrefix || suffix.Load() >= downloadBlock {
		t.Fatal(job.status, requests.Load(), suffix.Load())
	}
	if job.status.Downloaded != meta.size || book.data["first"].DayBytes != suffix.Load() || book.data["second"].DayBytes != meta.size-suffix.Load() {
		t.Fatal("duplicate bytes", job.status, book.data)
	}
	buf := make([]byte, downloadBlock)
	for off := int64(0); off < meta.size; off += downloadBlock {
		if !part.has(off, buf) || !bytes.Equal(buf, payload[off:off+downloadBlock]) {
			t.Fatal("bad checkpoint", off)
		}
	}
	t.Logf("elapsed=%s retained=%d suffix=%d billed=%d identical=true", elapsed.Round(time.Millisecond), suffix.Load(), downloadBlock-suffix.Load(), book.data["first"].DayBytes+book.data["second"].DayBytes)
}

func TestLocalRangeProgressAndEligibility(t *testing.T) {
	var completed atomic.Int64
	job := &localTransfers{}
	now := time.Now()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cs := []*http.Client{{}, {}}
	plan := newRangePlan(job, cs, downloadBlock, &completed)
	a := &rangeAttempt{link: 0, length: int(downloadBlock), block: int(downloadBlock), started: now.Add(-12 * time.Second), cancel: cancel}
	a.received.Store(128 << 10)
	a.last.Store(int64(11 * time.Second))
	plan.active[a] = struct{}{}
	plan.review(ctx, now)
	if ctx.Err() != nil {
		t.Fatal("slow progress mistaken for stall")
	}
	now = now.Add(5 * time.Second)
	job.paused = make(chan struct{})
	plan.review(ctx, now)
	if ctx.Err() != nil {
		t.Fatal("paused request was moved")
	}
	job.paused = nil
	cs[1].Transport = &meteredTransport{book: &usageBook{data: map[string]LinkUsage{"b": {Day: time.Now().Format("2006-01-02"), DayBytes: 1 << 20}}}, link: config.LocalLink{ID: "b", Daily: 1}}
	plan.review(ctx, now)
	if ctx.Err() != nil {
		t.Fatal("exhausted peer was selected")
	}
	cs[1].Transport = nil
	plan.review(ctx, now)
	if !errors.Is(context.Cause(ctx), errRangeHandoff) {
		t.Fatal("missed stall after resume")
	}
}

func TestLocalAdaptiveRequestSize(t *testing.T) {
	now := time.Now()
	p := rangePlan{links: []rangeLink{{bps: 300 << 10, sampled: now}, {bps: 4 << 20, sampled: now}}}
	if n := p.requestSize(0, 2<<20, now); n != 512<<10 {
		t.Fatal(n)
	}
	if n := p.requestSize(1, 2<<20, now); n != 2<<20 {
		t.Fatal(n)
	}
	if n := p.requestSize(0, 2<<20, now.Add(time.Minute)); n != 2<<20 {
		t.Fatal("stale sample", n)
	}
	if worthMoving(1<<20, 8<<20, 128<<10) || worthMoving(1<<20, 2<<20, 2<<20) {
		t.Fatal("insufficient benefit")
	}
}

func TestLocalSmallerRangesKeepCheckpointBoundaries(t *testing.T) {
	data := make([]byte, downloadBlock+27)
	for i := range data {
		data[i] = byte(i % 251)
	}
	var first atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") == "bytes=27-524314" {
			first.Store(true)
		}
		w.Header().Set("ETag", "\"v1\"")
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	clients, book := transferTestClients(t, srv)
	var completed atomic.Int64
	var job localTransfers
	plan := newRangePlan(&job, clients, 10*downloadBlock, &completed)
	now := time.Now()
	plan.links[0] = rangeLink{bps: 300 << 10, sampled: now}
	plan.links[1] = rangeLink{bps: 4 << 20, sampled: now}
	m := transferMeta{url: srv.URL, etag: "\"v1\"", size: int64(len(data))}
	out := make([]byte, downloadBlock)
	if err := plan.fetch(t.Context(), 0, m, 27, out); err != nil {
		t.Fatal(err)
	}
	if !first.Load() || !bytes.Equal(out, data[27:]) || book.data["first"].DayBytes != downloadBlock || job.status.Handoffs != 0 {
		t.Fatal("unexpected split, overlap or link", first.Load(), book.data, job.status)
	}
}
