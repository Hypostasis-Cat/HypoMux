package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

func TestSigningHelpCannotBecomeOutputPath(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("latest.json", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed([]byte("0123456789abcdef0123456789abcdef"))
	t.Setenv(privateKeyEnvironment, base64.StdEncoding.EncodeToString(key))
	for _, arg := range []string{"-h", "--h", "-help", "--help"} {
		var stderr bytes.Buffer
		code := run([]string{"-input", "latest.json", "-output", arg}, &stderr)
		if code != 0 || !strings.Contains(stderr.String(), "Usage of update-manifest-sign") {
			t.Errorf("%s: exit=%d, expected help, stderr=%q", arg, code, stderr.String())
		}
		if _, err := os.Stat(arg); !os.IsNotExist(err) {
			t.Errorf("%s: expected no output file, stat error=%v", arg, err)
		}
	}
}
