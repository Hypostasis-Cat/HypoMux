//go:build !windows

package identity

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateFileMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := saveKey(path, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadKey(nil, path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+".link"); err != nil {
		t.Fatal(err)
	}
	if _, err := loadKey(nil, path+".link"); err == nil {
		t.Fatal("symlinked key")
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadKey(nil, path); err == nil {
		t.Fatal("world-readable key")
	}
}
