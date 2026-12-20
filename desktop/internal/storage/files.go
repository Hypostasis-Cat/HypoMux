// Package storage provides private user data paths and atomic file replacement.
package storage

import (
	"fmt"
	"os"
	"path/filepath"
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

func WriteFile(path string, data []byte, permission os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temporary := path + ".tmp"
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, permission)
	if err != nil {
		return err
	}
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
	if err := os.Rename(temporary, path); err != nil {
		return fmt.Errorf("replace %s: %w", filepath.Base(path), err)
	}
	committed = true
	return nil
}
