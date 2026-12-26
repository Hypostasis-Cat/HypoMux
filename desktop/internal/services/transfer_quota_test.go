package services

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalWholeFileHonorsRemainingQuota(t *testing.T) {
	for _, mode := range []string{"ignored-range", "known-size", "exact-fit"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if mode == "known-size" && r.Header.Get("Range") == "bytes=0-0" {
					w.Header().Set("Content-Range", "bytes 0-0/16")
					w.WriteHeader(http.StatusPartialContent)
					_, _ = io.WriteString(w, "a")
					return
				}
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = io.WriteString(w, "abcdefghijklmnop")
			}))
			defer srv.Close()
			clients, book := transferTestClients(t, srv)
			meter := clients[0].Transport.(*meteredTransport)
			meter.link.Daily = 1
			used := int64(1<<20 - 15)
			if mode == "exact-fit" {
				used--
			}
			if err := meter.record(used, nil); err != nil {
				t.Fatal(err)
			}
			var job localTransfers
			probe, err := job.probeLinks(t.Context(), clients, srv.URL, false)
			if err != nil {
				t.Fatal(err)
			}
			var got bytes.Buffer
			if probe.full != nil {
				err = job.writeSingle(probe.full, probe.meta, &got)
			} else {
				err = job.single(t.Context(), clients[0], probe.meta, &got)
			}
			probe.close()
			if mode == "exact-fit" {
				if err != nil || got.String() != "abcdefghijklmnop" {
					t.Fatal("lost a permitted one-use response", err)
				}
				used += 16
			} else if !errors.Is(err, errFileLimit) || got.Len() != 0 {
				t.Fatal("consumed oversized full file", err)
			} else if mode == "known-size" {
				used++ // Only the probe byte.
			}
			if calls.Load() != 1 || meter.pending != 0 || book.data["first"].DayBytes != used {
				t.Fatal("replayed request or wrong usage", calls.Load(), meter.pending, book.data)
			}
		})
	}
}

func TestLocalConcurrentRangeReservations(t *testing.T) {
	const size = 1 << 20
	// Hold the two admitted requests open before any usage can be recorded.
	// All six other workers must be denied before the transport dials.
	gate := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		rangeTestResponse(w, 0, size-1, size)
		_, _ = w.Write(make([]byte, size))
	}))
	defer srv.Close()
	clients, book := transferTestClients(t, srv)
	meter := clients[0].Transport.(*meteredTransport)
	meter.link.Daily, meter.link.Monthly = 6, 2
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	meta := transferMeta{url: srv.URL, etag: "\"v1\"", size: size}
	results := make(chan error, rangeWorkers)
	for range rangeWorkers {
		go func() {
			_, err := readBlock(ctx, clients[0], meta, 0, make([]byte, size), nil)
			results <- err
		}()
	}
	for range rangeWorkers - 2 {
		if err := <-results; !errors.Is(err, errRangeLimit) {
			t.Fatal("expected quota denial before any payload", err)
		}
	}
	close(gate)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if meter.pending != 0 || calls.Load() != 2 || book.data["first"].MonthBytes != 2*size {
		t.Fatal("incorrect range billing", meter.pending, calls.Load(), book.data)
	}
}

func TestLocalHandoffNeedsTheWholeCheckpointRemainder(t *testing.T) {
	// A slow link can be reading a 256 KiB prefix of a 2 MiB checkpoint.
	// The one permitted handoff needs to cover all remaining subrequests.
	now := time.Now()
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	peer := &meteredTransport{book: &usageBook{data: map[string]LinkUsage{}}}
	peer.link.ID, peer.link.Daily = "peer", 1
	plan := newRangePlan(&localTransfers{}, []*http.Client{{}, {Transport: peer}}, downloadBlock, &atomic.Int64{})
	a := &rangeAttempt{link: 0, length: minRequest, block: int(downloadBlock), started: now.Add(-12 * time.Second), cancel: cancel}
	plan.active[a] = struct{}{}
	plan.review(ctx, now)
	if ctx.Err() != nil {
		t.Fatal("stopped a reader for a peer that could accept only the short request")
	}
	// An earlier subrequest and a verified partial prefix are both retained.
	a.offset = 1<<20 - minPrefix
	a.received.Store(minPrefix)
	plan.review(ctx, now)
	if !errors.Is(context.Cause(ctx), errRangeHandoff) {
		t.Fatal("missed an exact-fit handoff after a verified prefix")
	}
}

func TestLocalRangeFindsThirdLinkWithEnoughAllowance(t *testing.T) {
	first, calls := rangeFixture(t, "\"v1\"", make([]byte, downloadBlock))
	clients, _ := transferTestClients(t, first)
	clients[0].Transport.(*meteredTransport).link.Daily = 1
	clients[1].Transport.(*meteredTransport).link.Monthly = 1
	payload := bytes.Repeat([]byte{'c'}, int(downloadBlock))
	third, valid := rangeFixture(t, "\"v1\"", payload)
	tr := third.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", third.Listener.Addr().String())
	}
	t.Cleanup(tr.CloseIdleConnections)
	clients = append(clients, &http.Client{Transport: tr})
	var job localTransfers
	meta := transferMeta{url: first.URL, etag: "\"v1\"", size: downloadBlock}
	plan := newRangePlan(&job, clients, downloadBlock, &atomic.Int64{})
	plan.links[1] = rangeLink{bps: 100 << 20, sampled: time.Now()}
	buf := make([]byte, downloadBlock)
	if err := plan.fetch(t.Context(), 0, meta, 0, buf); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf, payload) || calls.Load() != 0 || valid.Load() != 1 || !plan.links[0].avoidUntil.IsZero() {
		t.Fatal("wasted retry or marked a quota-limited link unhealthy", calls.Load(), valid.Load())
	}
}

func TestLocalRangeIsolatesOnlyUnambiguousSecondaryResponses(t *testing.T) {
	for _, mode := range []string{"html", "new-200", "new-206", "duplicate", "compressed-html", "weak", "wrong-range", "changed-primary"} {
		t.Run(mode, func(t *testing.T) {
			const size = 32
			payload := bytes.Repeat([]byte{'a'}, size)
			tag := "\"v1\""
			if mode == "changed-primary" {
				tag = "\"v3\""
			}
			primary, calls := rangeFixture(t, tag, payload)
			var other atomic.Int32
			secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				other.Add(1)
				if r.Header.Get("If-Range") != "\"v1\"" {
					t.Error("lost validator")
				}
				if mode == "html" || mode == "compressed-html" {
					w.Header().Set("Content-Type", "text/html; charset=UTF-8")
					if mode == "compressed-html" {
						w.Header().Set("Content-Encoding", "gzip")
					}
					_, _ = io.WriteString(w, "<html>Sign in</html>")
					return
				}
				w.Header().Set("ETag", "\"v2\"")
				w.Header().Set("Content-Type", "application/octet-stream")
				if mode != "new-200" {
					w.Header().Set("Content-Range", "bytes 0-31/32")
					if mode == "duplicate" {
						w.Header().Add("ETag", "\"v1\"")
					}
					if mode == "weak" {
						w.Header().Set("ETag", "W/\"v2\"")
					}
					if mode == "wrong-range" {
						w.Header().Set("Content-Range", "bytes 1-32/32")
					}
					w.WriteHeader(http.StatusPartialContent)
				}
				_, _ = w.Write(bytes.Repeat([]byte{'!'}, size))
			}))
			defer secondary.Close()
			clients, book := transferTestClients(t, primary)
			meter := clients[1].Transport.(*meteredTransport)
			meter.link.Daily = 1
			meter.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", secondary.Listener.Addr().String())
			}
			meta := transferMeta{url: primary.URL, etag: "\"v1\"", size: size}
			plan := newRangePlan(&localTransfers{}, clients, size, &atomic.Int64{})
			buf := make([]byte, size)
			err := plan.fetch(t.Context(), 1, meta, 0, buf)
			if other.Load() != 1 || meter.pending != 0 || book.data["second"].DayBytes != 0 {
				t.Fatal("secondary body read or reservation leaked")
			}
			switch mode {
			case "html", "new-200", "new-206":
				if err != nil || !bytes.Equal(buf, payload) {
					t.Fatal("failed to recover verified bytes", err)
				}
				if err := plan.fetch(t.Context(), 1, meta, 0, buf); err != nil || other.Load() != 1 || calls.Load() != 2 {
					t.Fatal("reused isolated link", err)
				}
			default:
				if err == nil || !bytes.Equal(buf, make([]byte, size)) || calls.Load() > 1 {
					t.Fatal("accepted unverified bytes or retried an invalid response", err)
				}
			}
		})
	}
}

// A failed dial must release the whole reservation. A truncated body must
// consume only what was actually read, leaving the exact remainder usable.
func TestLocalRangeReleasesUnreadBytes(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := 0
		if requests.Add(1) > 1 {
			start = 1234
		}
		rangeTestResponse(w, start, int(downloadBlock)-1, int(downloadBlock))
		if start == 0 {
			_, _ = w.Write(make([]byte, 1234))
			return
		}
		_, _ = w.Write(make([]byte, int(downloadBlock)-start))
	}))
	defer srv.Close()
	clients, book := transferTestClients(t, srv)
	meter := clients[0].Transport.(*meteredTransport)
	meter.link.Daily = 2
	var attempts atomic.Int32
	meter.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if attempts.Add(1) == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	buf := make([]byte, downloadBlock)
	meta := transferMeta{url: srv.URL, etag: "\"v1\"", size: downloadBlock}
	for _, want := range []int{0, 1234} {
		n, err := readBlock(t.Context(), clients[0], meta, 0, buf, nil)
		if err == nil || n != want {
			t.Fatal("expected failure", n, err)
		}
	}
	n, err := readBlock(t.Context(), clients[0], meta, 1234, buf[1234:], nil)
	if err != nil || n != len(buf)-1234 || book.data["first"].DayBytes != downloadBlock || meter.admit(0, false) == nil {
		t.Fatal("incorrect remaining allowance", n, err)
	}
}
