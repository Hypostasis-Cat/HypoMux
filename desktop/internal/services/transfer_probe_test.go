package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalProbeUsesOnlyAuthorizedLinks(t *testing.T) {
	for _, tc := range []struct {
		name                string
		first               string
		allow               bool
		count, want, winner int
		fail                bool
	}{
		{"fast", "ok", true, 2, 1, 0, false},
		{"single", "invalid", true, 1, 1, 0, true},
		{"off", "invalid", false, 2, 1, 0, true},
		{"invalid-first", "invalid", true, 2, 2, 1, false},
		{"delayed-first", "slow", true, 2, 2, 1, false},
		{"both-invalid", "both", true, 2, 2, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			closed := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if r.Method != http.MethodGet || r.Header.Get("Range") != "bytes=0-0" {
					t.Errorf("wrong probe %s %s", r.Method, r.Header.Get("Range"))
				}
				if n == 1 && tc.first == "slow" {
					<-r.Context().Done()
					close(closed)
					return
				}
				if n == 1 && tc.first == "invalid" || tc.first == "both" {
					rangeTestResponse(w, 0, 1, 100)
					_, _ = w.Write([]byte("ab"))
					return
				}
				rangeTestResponse(w, 0, 0, 100)
				_, _ = w.Write([]byte("a"))
			}))
			defer srv.Close()
			cs, book := transferTestClients(t, srv)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var job localTransfers
			start := time.Now()
			p, err := job.probeLinks(ctx, cs[:tc.count], srv.URL, tc.allow)
			if (err != nil) != tc.fail || p.first != tc.winner || int(calls.Load()) != tc.want || p.triedAlternate != (tc.want > 1) {
				t.Fatal("probe", p, err, calls.Load())
			}
			if tc.fail {
				return
			}
			order := p.downloadClients(cs[:tc.count])
			if order[0] != cs[tc.winner] || p.meta.size != 100 || p.meta.etag != "\"v1\"" {
				t.Fatal("wrong metadata or order", p, order)
			}
			if tc.first == "invalid" && len(order) != 1 {
				t.Fatal("reused failed link")
			}
			if tc.first == "slow" {
				if time.Since(start) < alternateProbeDelay || len(order) != 2 {
					t.Fatal("speculative or excluded slow link")
				}
				select {
				case <-closed:
				case <-ctx.Done():
					t.Fatal("loser not cancelled")
				}
			}
			if book.data["first"].DayBytes+book.data["second"].DayBytes != 1 {
				t.Fatal("probe not metered", book.data)
			}
		})
	}
}

func TestLocalProbeCancelsBeforeFallback(t *testing.T) {
	var job localTransfers
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()
	_, err := job.probeLinks(ctx, []*http.Client{srv.Client(), srv.Client()}, srv.URL, true)
	if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func TestLocalProbeReusesWholeResponse(t *testing.T) {
	for _, hedge := range []bool{false, true} {
		t.Run(fmt.Sprint(hedge), func(t *testing.T) {
			var calls atomic.Int32
			release := make(chan struct{})
			const payload = "one-time response"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 && hedge {
					http.Error(w, "no route", http.StatusServiceUnavailable)
					return
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				select {
				case <-release:
					_, _ = io.WriteString(w, payload)
				case <-r.Context().Done():
				}
			}))
			defer srv.Close()
			cs, book := transferTestClients(t, srv)
			var job localTransfers
			ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
			defer stop()
			p, err := job.probeLinks(ctx, cs, srv.URL, hedge)
			close(release)
			if err != nil || p.full == nil {
				t.Fatal("missing open file body", err)
			}
			defer p.close()
			var got bytes.Buffer
			if err := job.writeSingle(p.full, p.meta, &got); err != nil || got.String() != payload {
				t.Fatal(err, got.String())
			}
			if int(calls.Load()) != 1+p.first || book.data["first"].DayBytes+book.data["second"].DayBytes != int64(len(payload)) {
				t.Fatal("replayed or misbilled", calls.Load(), book.data)
			}
		})
	}
}

func TestLocalWholeFileRejectsPartialBodyMarkedOK(t *testing.T) {
	for _, mode := range []string{"probe", "single", "alternate"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if mode == "alternate" && n == 2 {
					rangeTestResponse(w, 0, 0, 100)
					_, _ = io.WriteString(w, "a")
					return
				}
				// Some intermediaries preserve the partial body and Content-Range
				// while changing the status to 200. One byte is not a whole file.
				w.Header().Set("Content-Range", "bytes 0-0/100")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "a")
			}))
			defer srv.Close()
			clients, book := transferTestClients(t, srv)
			var job localTransfers
			if mode == "single" {
				var dst bytes.Buffer
				err := job.single(t.Context(), clients[0], transferMeta{url: srv.URL, size: 1}, &dst)
				if err == nil || dst.Len() != 0 || calls.Load() != 1 || book.data["first"].DayBytes != 0 {
					t.Fatal("accepted partial body on single-link fallback", err, dst.Len(), calls.Load())
				}
				return
			}
			p, err := job.probeLinks(t.Context(), clients, srv.URL, mode == "alternate")
			defer p.close()
			if mode == "alternate" {
				if err != nil || p.first != 1 || p.meta.size != 100 || p.full != nil || calls.Load() != 2 {
					t.Fatal("invalid partial response won the probe", err, p.first, p.meta.size, calls.Load())
				}
			} else if err == nil || p.full != nil || calls.Load() != 1 {
				t.Fatal("accepted a one-byte probe as a whole file", err, calls.Load())
			}
		})
	}
}

func TestLocalRejectsInvalidTransferTags(t *testing.T) {
	for _, tag := range []string{"", "W/\"v1\"", "v1", "\"v 1\"", "\"a\",\"b\"", "\"a\tb\"", "\"a\x7f\""} {
		if strongTransferTag(tag) {
			t.Fatal(tag)
		}
	}
	if !strongTransferTag("\"v1\"") || !strongTransferTag("\"\"") {
		t.Fatal("rejected strong validator")
	}
}

type brokenRangeDisk struct{ writes atomic.Int32 }

func (w *brokenRangeDisk) WriteAt(_ []byte, _ int64) (int, error) {
	w.writes.Add(1)
	return 0, io.ErrShortWrite
}

func TestLocalHandoffRejectsChangedContentAndDiskErrors(t *testing.T) {
	for _, problem := range []string{"etag", "range", "short", "disk", "cancel"} {
		t.Run(problem, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count := calls.Add(1)
				if count == 1 || problem == "short" {
					rangeTestResponse(w, 0, 4095, 4096)
					_, _ = w.Write([]byte("broken"))
					if problem == "cancel" {
						cancel()
					}
					return
				}
				switch problem {
				case "etag":
					w.Header().Set("ETag", "\"v2\"")
					w.Header().Set("Content-Range", "bytes 0-4095/4096")
					w.WriteHeader(http.StatusPartialContent)
				case "range":
					rangeTestResponse(w, 1, 4096, 4096)
				default:
					rangeTestResponse(w, 0, 4095, 4096)
				}
				_, _ = w.Write(bytes.Repeat([]byte("a"), 4096))
			}))
			defer srv.Close()
			var job localTransfers
			var disk brokenRangeDisk
			cs, _ := transferTestClients(t, srv)
			m := transferMeta{url: srv.URL, etag: "\"v1\"", size: 4096}
			err := job.ranges(ctx, cs, m, &disk, m.size, m.size, true)
			if err == nil || job.status.Downloaded != 0 {
				t.Fatal("published invalid block", err, job.status)
			}
			if problem == "cancel" {
				if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
					t.Fatal("retried cancel", err, calls.Load())
				}
				return
			}
			if calls.Load() != 2 || job.status.Handoffs != 1 {
				t.Fatal("unbounded retry", calls.Load(), job.status)
			}
			if problem == "disk" {
				if !errors.Is(err, io.ErrShortWrite) || disk.writes.Load() != 1 {
					t.Fatal("disk write retried", err, disk.writes.Load())
				}
			} else if disk.writes.Load() != 0 {
				t.Fatal("wrote invalid response")
			}
		})
	}
}
