package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteFileLeavesSiblingAloneAndPublishesWholeValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	sentinel := []byte("owned by a different program")
	if err := os.WriteFile(path+".tmp", sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	const workers = 8
	done := make(chan error, workers)
	for i := range workers {
		go func() { done <- WriteFile(path, bytes.Repeat([]byte{byte(i)}, 32768), 0600) }()
	}
	for range workers {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	content, err := os.ReadFile(path)
	if err != nil || len(content) != 32768 || !bytes.Equal(content, bytes.Repeat(content[:1], len(content))) {
		t.Fatalf("partial write: %d bytes %v", len(content), err)
	}
	saved, err := os.ReadFile(path + ".tmp")
	if err != nil || !bytes.Equal(saved, sentinel) {
		t.Fatalf("stale file modified: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("unexpected partial files: %v %v", entries, err)
	}
}

func TestPublishFailureCleansOnlyOwnedTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "already-a-directory")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(path, []byte("cannot replace"), 0600); err == nil {
		t.Fatal("replaced a directory")
	}
	contents, err := os.ReadDir(dir)
	if err != nil || len(contents) != 1 || !contents[0].IsDir() {
		t.Fatalf("unexpected files after failure: %v, %v", contents, err)
	}
}
