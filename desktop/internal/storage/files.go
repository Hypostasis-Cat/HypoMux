// Package storage provides private user data paths and atomic file replacement.
package storage

import (
	"bytes"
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
	return WriteFileWithRename(path, data, permission, replace)
}

// WriteVerifiedFile rereads the flushed private file before making it visible.
// Use this for settings and migration data that may be the only rollback copy.
func WriteVerifiedFile(path string, data []byte, permission os.FileMode) error {
	return WriteVerifiedFileIf(path, data, permission, nil)
}

// WriteVerifiedFileIf lets the single owner recheck the destination after
// flushing the temporary file. A conflict leaves the destination intact.
func WriteVerifiedFileIf(path string, data []byte, permission os.FileMode, check func() error) error {
	return WriteFileWithRename(path, data, permission, func(temporary, final string) error {
		actual, err := os.ReadFile(temporary)
		if err != nil {
			return err
		}
		if !bytes.Equal(actual, data) {
			return fmt.Errorf("read-back mismatch")
		}
		if check != nil {
			if err := check(); err != nil {
				return err
			}
		}
		return replace(temporary, final)
	})
}

func replace(temporary, final string) error {
	publish.Lock()
	defer publish.Unlock()
	return os.Rename(temporary, final)
}

// WriteFileWithRename shares exclusive temporary creation, sync and cleanup
// with writers that have their own publication lock and replacement policy.
func WriteFileWithRename(path string, data []byte, permission os.FileMode, rename func(string, string) error) error {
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
	err = rename(temporary, path)
	if err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	committed = true
	return nil
}
