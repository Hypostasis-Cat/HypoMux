//go:build windows

package tun

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/fileintegrity"
)

func TestWritePinnedConfigStagesExactBytesAndRemovesFile(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "source.json")
	data := []byte(`{"route":{"final":"aggregation"}}`)
	if err := os.WriteFile(source, data, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := fileintegrity.SHA256Bytes(data)
	staged, remove, err := writePinnedConfig(data, directory, digest)
	if err != nil {
		t.Fatal(err)
	}
	if staged == source {
		t.Fatal("configuration was not copied to a separate protected path")
	}
	stagedData, err := os.ReadFile(staged)
	if err != nil {
		t.Fatal(err)
	}
	if string(stagedData) != string(data) {
		t.Fatalf("staged bytes = %q", stagedData)
	}
	remove()
	remove()
	if _, err := os.Stat(staged); !os.IsNotExist(err) {
		t.Fatalf("staged config was not removed: %v", err)
	}
}

func TestWritePinnedConfigRejectsDigestMismatch(t *testing.T) {
	directory := t.TempDir()
	if _, _, err := writePinnedConfig([]byte("{}"), directory, strings.Repeat("0", 64)); err == nil {
		t.Fatal("configuration with a mismatched digest was staged")
	}
}

func TestProtectedStagingUsesSnapshotAndPrivatePersistentCache(t *testing.T) {
	_, original := managedPlan(t)
	first, err := AuthorizeProtectedConfig(original, "S-1-5-21-1001")
	if err != nil {
		t.Fatal(err)
	}
	second, err := AuthorizeProtectedConfig(original, "S-1-5-21-1002")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(original.ConfigPath); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	exe, err := filepath.Abs("../../../bin/sing-box.exe")
	if err != nil {
		t.Fatal(err)
	}
	stage := func(cfg Config) string {
		t.Helper()
		cfg.Executable = exe
		normalized, err := normalizeConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		path, remove, err := stageProtectedConfig(&normalized, dir)
		if err != nil {
			t.Fatal(err)
		}
		defer remove()
		normalized.ConfigPath = path
		if _, err := inspectStagedConfig(normalized); err != nil || normalized.ConfigSHA256 == original.ConfigSHA256 {
			t.Fatalf("protected digest was not re-pinned: %v", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var doc configObject
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		cache := doc["experimental"].(configObject)["cache_file"].(configObject)
		db := cache["path"].(string)
		if filepath.Dir(db) != dir || cache["store_fakeip"] != true {
			t.Fatalf("bad managed cache: %v", cache)
		}
		if out, err := exec.Command(exe, "check", "--disable-color", "-c", path).CombinedOutput(); err != nil {
			t.Fatalf("managed configuration failed bundled check: %v\n%s", err, out)
		}
		if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := inspectStagedConfig(normalized); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
			t.Fatalf("staged file modification was not detected: %v", err)
		}
		return db
	}
	cache := stage(first)
	if stage(first) != cache || stage(second) == cache {
		t.Fatal("cache must be stable per account and separate across accounts")
	}
	if err := os.WriteFile(cache, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(cache, filepath.Join(dir, "second.db")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := stageProtectedConfig(&first, dir); err == nil {
		t.Fatal("accepted a cache with another hard link")
	}
}

func TestPrivilegedInputsRejectNonLocalPaths(t *testing.T) {
	for _, path := range []string{`\\host\dir\runtime\sing-box.json`, `\\?\C:\runtime\sing-box.json`, `C:\runtime\sing-box.json:stream`, `C:relative`} {
		if err := checkLocalConfigPath(path); err == nil {
			t.Errorf("accepted nonlocal or ambiguous path %q", path)
		}
	}
}

func TestTrustedConfigACLHasOnlySystemAndAdministrators(t *testing.T) {
	for _, forbidden := range []string{";;;AU)", ";;;BU)", ";;;WD)"} {
		if strings.Contains(trustedConfigDirectorySDDL, forbidden) {
			t.Fatalf("trusted config ACL contains broad principal %q: %s", forbidden, trustedConfigDirectorySDDL)
		}
	}
	for _, required := range []string{"O:BA", ";;;SY)", ";;;BA)"} {
		if !strings.Contains(trustedConfigDirectorySDDL, required) {
			t.Fatalf("trusted config ACL is missing %q: %s", required, trustedConfigDirectorySDDL)
		}
	}
}
