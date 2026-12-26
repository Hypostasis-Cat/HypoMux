//go:build windows

package services

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalResumeSurvivesExitButNotExplicitCancel(t *testing.T) {
	dir := t.TempDir()
	meta := transferMeta{url: "https://example.test/file", etag: `"v1"`, size: downloadBlock + 5}
	part, err := openCheckpoint(dir, meta)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte{'x'}, int(downloadBlock))
	if _, err = part.WriteAt(payload, 0); err != nil {
		part.discard()
		t.Fatal(err)
	}
	part.abort(errTransferInterrupted)
	resumed, err := openCheckpoint(dir, meta)
	if err != nil {
		t.Fatal(err)
	}
	if !resumed.has(0, make([]byte, downloadBlock)) {
		t.Error("lost verified block on Agent exit")
	}
	resumed.abort(context.Canceled)
	plain, err := openCheckpoint(dir, transferMeta{size: 10})
	if err != nil {
		t.Fatal(err)
	}
	plain.abort(errTransferInterrupted)
	for _, path := range []string{part.Name(), part.index.Name(), plain.Name()} {
		if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected temporary file after cleanup %s: %v", path, err)
		}
	}
}

func TestLocalResumeVerifiesBlocksAndRejectsChangedVersion(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("ABCD"), int(downloadBlock/2+100))
	srv, requests := rangeFixture(t, "\"v1\"", data)
	m, err := probeTransfer(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	part, err := openCheckpoint(dir, m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.WriteAt(data[:downloadBlock], 0); err != nil {
		t.Fatal(err)
	}
	if _, err = part.WriteAt(data[downloadBlock:2*downloadBlock], downloadBlock); err != nil {
		t.Fatal(err)
	}
	if _, err = part.File.WriteAt([]byte("broken"), downloadBlock); err != nil {
		t.Fatal(err)
	}
	part.close()
	restored, err := openCheckpoint(dir, m)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.discard()
	changed := m
	changed.etag = "\"v2\""
	other, err := openCheckpoint(dir, changed)
	if err != nil {
		t.Fatal(err)
	}
	defer other.discard()
	if other.Name() == restored.Name() || other.has(0, make([]byte, downloadBlock)) {
		t.Fatal("changed version reused partial")
	}
	var tfr localTransfers
	if err = tfr.ranges(context.Background(), []*http.Client{srv.Client()}, m, restored, m.size, downloadBlock, true); err != nil {
		t.Fatal(err)
	}
	if tfr.status.Resumed != downloadBlock || requests.Load() != 3 {
		t.Fatal("unexpected refetch", tfr.status, requests.Load())
	}
	dest := filepath.Join(dir, "verified.bin")
	restored.close()
	if err = publishDownload(restored.Name(), dest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(data, got) {
		t.Fatal("restore failed", err)
	}
	if zone, e := os.ReadFile(dest + ":Zone.Identifier"); e != nil || !bytes.Contains(zone, []byte("ZoneId=3")) {
		t.Fatal("missing Internet marker")
	}
}
