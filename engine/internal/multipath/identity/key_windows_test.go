package identity

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDeviceKeyAtRest(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	fixture := []byte("-----BEGIN PRIVATE KEY-----\nfixture\n")
	if err := saveKey(path, fixture); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || bytes.Contains(b, fixture) {
		t.Fatal("plaintext key", err)
	}
	decoded, err := loadKey(nil, path)
	if err != nil || !bytes.Equal(decoded, fixture) {
		t.Fatal("user-bound roundtrip", err)
	}
	if err = os.WriteFile(path, fixture, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = loadKey(nil, path); err == nil {
		t.Fatal("plaintext fallback")
	}
}
