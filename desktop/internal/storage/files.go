// Package storage provides private user data paths and atomic file replacement.
package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

func Directory() string {
	if configured := os.Getenv("HYPOMUX_DATA_DIR"); configured != "" {
		if expanded, err := filepath.Abs(os.ExpandEnv(configured)); err == nil {
			return expanded
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		if root, configErr := os.UserConfigDir(); configErr == nil && root != "" {
			return filepath.Join(root, "HypoMux")
		}
		return filepath.Join(os.TempDir(), "HypoMux")
	}
	return filepath.Join(home, ".hypomux")
}

// Windows can fail two simultaneous MoveFileEx replacements of a single
// target with ACCESS_DENIED. Only serialize publication, never file I/O
// or Sync. Shared settings have a single process owner enforced by Claim.
var publish sync.Mutex

func WriteFile(path string, data []byte, permission os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// Exclusive creation prevents a concurrent writer (or a stale .tmp link)
	// from sharing the file we are about to flush and publish.
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	committed := false
	closed := false
	defer func() {
		if !closed {
			_ = file.Close()
		}
		if !committed {
			_ = os.Remove(temporary)
		}
	}()
	if permission.Perm() != 0o600 {
		if err = file.Chmod(permission); err != nil {
			return err
		}
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	closed = true
	publish.Lock()
	err = os.Rename(temporary, path)
	publish.Unlock()
	if err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	committed = true
	return nil
}
