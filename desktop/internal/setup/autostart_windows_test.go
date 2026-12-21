//go:build windows

package setup

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows/registry"
)

type loginFixture struct {
	value         string
	kind          uint32
	deny, discard bool
}

func (f *loginFixture) GetStringValue(string) (string, uint32, error) {
	return f.value, f.kind, nil
}
func (f *loginFixture) SetStringValue(_ string, value string) error {
	if f.deny {
		return errors.New("access denied")
	}
	if !f.discard {
		f.value, f.kind = value, registry.SZ
	}
	return nil
}
func (f *loginFixture) SetExpandStringValue(_ string, value string) error {
	f.value, f.kind = value, registry.EXPAND_SZ
	return nil
}

type loginPlatform struct {
	*fakePlatform
	key *loginFixture
}

func (*loginPlatform) Snapshot(string) (json.RawMessage, error) {
	return json.Marshal(systemState{})
}
func (p *loginPlatform) Restore(_ string, b json.RawMessage) error {
	var s systemState
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s.Autostart == nil {
		return errors.New("login change not journaled")
	}
	return s.Autostart.replace(p.key, true)
}

func TestAutostartDirectoryMigration(t *testing.T) {
	for _, mode := range []string{"commit", "denied", "lost-write", "crash", "external-change"} {
		t.Run(mode, func(t *testing.T) {
			tx, items, fake := fixture(t)
			old := `"%LOCALAPPDATA%\旧版\hypomux.exe" --silent`
			change := autostartChange{Previous: old, Type: registry.EXPAND_SZ, Next: `"` + items[0].Target + `" --silent`}
			key := &loginFixture{value: old, kind: registry.EXPAND_SZ, deny: mode == "denied", discard: mode == "lost-write"}
			tx.Platform = &loginPlatform{fake, key}
			tx.MarkerPath = filepath.Join(filepath.Dir(tx.Root), "setup.pending")
			tx.BeforeCommit = func(j *Journal) error {
				if err := tx.commitAutostart(j, key, change); err != nil {
					return err
				}
				if mode == "crash" || mode == "external-change" {
					return errors.New("power loss after updating login path")
				}
				return nil
			}
			if err := tx.Begin(items); err != nil {
				t.Fatal(err)
			}
			if err := tx.Apply(); err != nil {
				t.Fatal(err)
			}
			err := tx.Commit()
			if mode == "commit" {
				if err != nil || key.value != change.Next || key.kind != registry.SZ {
					t.Fatalf("migration failed: %#v %v", key, err)
				}
				return
			}
			if err == nil {
				t.Fatal("committed incomplete login migration")
			}
			mustText(t, tx.MarkerPath, "")
			if mode == "external-change" {
				key.value = "another installation"
			}
			if err := tx.Recover(); err != nil {
				t.Fatal(err)
			}
			mustText(t, items[0].Target, "old hypomux.exe")
			if mode == "external-change" {
				if key.value != "another installation" {
					t.Fatal("overwrote external change")
				}
			} else if key.value != old || key.kind != registry.EXPAND_SZ {
				t.Fatalf("original login command not restored: %#v", key)
			}
		})
	}
}
