//go:build windows

package services

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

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
