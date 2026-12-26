package services

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func rangeFixture(t *testing.T, tag string, source []byte) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("ETag", tag)
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeContent(w, r, "asset.bin", time.Time{}, bytes.NewReader(source))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

func TestLocalRangesIntegrityAndVersion(t *testing.T) {
	data := bytes.Repeat([]byte("123456789ab"), 15427)
	srv, _ := rangeFixture(t, "\"v1\"", data)
	ctx := context.Background()
	m, err := probeTransfer(ctx, srv.Client(), srv.URL)
	if err != nil || m.size != int64(len(data)) || m.etag != "\"v1\"" {
		t.Fatal(m, err)
	}
	var job localTransfers
	f, err := os.CreateTemp(t.TempDir(), "result")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = job.ranges(ctx, []*http.Client{srv.Client(), srv.Client()}, m, f, m.size, 8192, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(f)
	if err != nil || !bytes.Equal(body, data) || job.status.Downloaded != m.size {
		t.Fatal("completion mismatch", err)
	}
	m.etag = "\"v2\""
	if err := job.ranges(ctx, []*http.Client{srv.Client()}, m, nil, m.size, 1024, true); err == nil {
		t.Fatal("accepted changed ETag / 200")
	}
	weak, _ := rangeFixture(t, "W/\"x\"", data)
	weakMeta, err := probeTransfer(ctx, weak.Client(), weak.URL)
	if err != nil || weakMeta.etag != "" {
		t.Fatal("weak validator enabled parallel writes")
	}
	var out bytes.Buffer
	if err := job.single(ctx, weak.Client(), weakMeta, &out); err != nil || !bytes.Equal(data, out.Bytes()) {
		t.Fatal("fallback failed", err)
	}
}

func TestLocalCompareAndCancel(t *testing.T) {
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	srv, calls := rangeFixture(t, "\"v1\"", make([]byte, 8<<20))
	m, err := probeTransfer(ctx, srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var job localTransfers
	err = job.compareLinks(ctx, []*http.Client{srv.Client(), srv.Client()}, []AdapterView{{Name: "A"}, {Name: "B"}}, m, func() error { return nil })
	if err != nil || job.status.Downloaded != 48<<20 || len(job.status.Results) != 3 || calls.Load() != 97 {
		t.Fatal(err, job.status, calls.Load())
	}
	var s DiagnosticsService
	s.transfers.cancel = stop
	s.transfers.status.State = "running"
	if status, e := s.LocalTransferAction("pause"); e != nil || status.State != "paused" {
		t.Fatal(status, e)
	}
	if _, e := s.LocalTransferAction("cancel"); e != nil {
		t.Fatal(e)
	}
	if err = s.transfers.wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func TestLocalTransferRejectsInvalidSources(t *testing.T) {
	var s DiagnosticsService
	for _, raw := range []string{"file:///x", "https://user:pass@somewhere.invalid/", "https://", "invalid"} {
		if _, err := s.StartLocalTransfer(TransferRequest{URL: raw}); err == nil {
			t.Fatal(raw)
		}
	}
	a := AdapterView{ID: "a", Operational: true, Selected: true, Address: "127.0.0.1"}
	if _, e := transferAdapters([]AdapterView{a}, []string{"a"}); e == nil {
		t.Fatal("disabled NIC allowed")
	}
	a.Allowed = true
	if _, e := transferAdapters([]AdapterView{a}, []string{"a", "a"}); e == nil {
		t.Fatal("duplicate NIC allowed")
	}
}
func TestLocalDownloadNeverReplacesExisting(t *testing.T) {
	d := t.TempDir()
	part := filepath.Join(d, "file.part")
	dst := filepath.Join(d, "file.bin")
	if err := os.WriteFile(dst, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(part, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishDownload(part, dst); err == nil {
		t.Fatal("replaced existing output")
	}
	got, _ := os.ReadFile(dst)
	if string(got) != "original" {
		t.Fatal(string(got))
	}
}

func TestLocalTransferShutdownInterruptsComparison(t *testing.T) {
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	waitForStart := func() context.Context {
		t.Helper()
		select {
		case ctx := <-entered:
			return ctx
		case <-time.After(2 * time.Second):
			t.Fatal("comparison did not reach the lifecycle gate")
			return nil
		}
	}
	s := &DiagnosticsService{
		listAdapters: func() ([]AdapterView, error) {
			return []AdapterView{
				{ID: "a", Operational: true, Selected: true, Allowed: true, Address: "127.0.0.1"},
				{ID: "b", Operational: true, Selected: true, Allowed: true, Address: "127.0.0.2"},
			}, nil
		},
		natAcquireIdle: func(ctx context.Context) (func(), error) {
			entered <- ctx
			<-ctx.Done()
			<-release
			return nil, ctx.Err()
		},
	}
	req := TransferRequest{URL: "https://example.test/file.bin", Adapters: []string{"a", "b"}, Compare: true}
	if _, err := s.StartLocalTransfer(req); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		s.LocalTransferAction("cancel")
	})
	running := waitForStart()
	done := s.Shutdown()
	if !errors.Is(context.Cause(running), errTransferInterrupted) {
		t.Error("shutdown left the comparison alive or treated exit as a user cancel")
	}
	select {
	case <-done:
		t.Error("reported shutdown before the worker returned")
	default:
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("comparison did not finish during shutdown")
	}
	if status := s.LocalTransferStatus(); status.State != "failed" || status.Error != string(errTransferInterrupted) {
		t.Fatal("unexpected interruption status", status)
	}
	if _, err := s.StartLocalTransfer(req); !errors.Is(err, errTransferInterrupted) {
		t.Fatal("allowed a new job during shutdown", err)
	}
	s.ResumeAfterFailedExit()
	if _, err := s.StartLocalTransfer(req); err != nil {
		t.Fatal("could not start again after failed exit", err)
	}
	again := waitForStart()
	if _, err := s.LocalTransferAction("cancel"); err != nil {
		t.Fatal(err)
	}
	if done = s.Shutdown(); done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("explicit cancellation did not finish")
		}
	}
	if !errors.Is(context.Cause(again), context.Canceled) || s.LocalTransferStatus().State != "cancelled" {
		t.Fatal("exit overrode an explicit cancellation")
	}
}

func TestLocalTransferShutdownDuringAdapterScan(t *testing.T) {
	s := &DiagnosticsService{}
	s.listAdapters = func() ([]AdapterView, error) {
		// Simulate an admitted request completing its scan after drain begins.
		if s.Shutdown() != nil {
			t.Fatal("unexpected active job")
		}
		return []AdapterView{{ID: "a", Operational: true, Selected: true, Allowed: true, Address: "127.0.0.1"}}, nil
	}
	req := TransferRequest{URL: "http://127.0.0.1:1/file.bin", Adapters: []string{"a"}}
	if _, err := s.StartLocalTransfer(req); !errors.Is(err, errTransferInterrupted) {
		t.Fatal("admitted a new download after teardown began", err)
	}
}
