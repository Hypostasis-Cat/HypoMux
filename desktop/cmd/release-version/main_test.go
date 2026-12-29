package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseVersionDefaultsOnlyWhenOmitted(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte("3.0.0-beta.6\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"default", nil, "3.0.0-beta.6"},
		{"RC tag", []string{"-tag", "v3.0.0-rc.1"}, "3.0.0-rc.1"},
		{"stable version", []string{"-version", "3.0.0"}, "3.0.0"},
		{"bare prefix", []string{"-tag", "v"}, ""},
		{"empty tag", []string{"-tag", ""}, ""},
		{"empty version", []string{"-version", ""}, ""},
		{"missing prefix", []string{"-tag", "3.0.0"}, ""},
		{"both specified", []string{"-version", "", "-tag", "v3.0.0"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := filepath.Join(t.TempDir(), "github-output")
			args := append([]string{"-root", root, "-github-output", output}, tc.args...)
			err := run(flag.NewFlagSet("release-version", flag.ContinueOnError), args)
			if tc.want == "" {
				if err == nil {
					t.Fatal("invalid version accepted")
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatal("invalid version produced workflow outputs")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(output)
			if err != nil || !strings.HasPrefix(string(data), "version="+tc.want+"\n") {
				t.Fatalf("workflow output = %q, %v", data, err)
			}
		})
	}
}
