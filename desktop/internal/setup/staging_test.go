package setup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func noCopies(t *testing.T, tx *Transaction) {
	t.Helper()
	files, err := os.ReadDir(tx.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if name := file.Name(); strings.HasPrefix(name, "new-") || strings.HasPrefix(name, "old-") || name == "journal.json.new" {
			t.Errorf("unexpected leftover %s", name)
		}
	}
	if tx.MarkerPath != "" {
		if _, err := os.Stat(tx.MarkerPath); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("maintenance marker remained: %v", err)
		}
	}
}

func TestSharedSourceKeepsIndependentTargetsAndBackups(t *testing.T) {
	for _, mode := range []string{"commit", "rollback", "crash", "damaged"} {
		t.Run(mode, func(t *testing.T) {
			tx, items, p := fixture(t)
			tx.MarkerPath = filepath.Join(filepath.Dir(tx.Root), "setup.pending")
			items[1].Source = items[0].Source
			if err := tx.Begin(items); err != nil {
				t.Fatal(err)
			}
			j, err := tx.load()
			if err != nil || j.Version != 2 || j.Items[1].Staged != j.Items[0].Staged {
				t.Fatalf("expected one shared source: %+v, %v", j, err)
			}
			mustText(t, filepath.Join(tx.Root, "old-0"), "old hypomux.exe")
			mustText(t, filepath.Join(tx.Root, "old-1"), "old core.exe")
			if _, err := os.Stat(filepath.Join(tx.Root, "new-1")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("duplicate staged file", err)
			}
			if mode == "damaged" {
				mustWrite(t, filepath.Join(tx.Root, "new-0"), "corrupt")
				if err := tx.armRecovery(); err == nil || p.stops != 0 {
					t.Fatal("damaged shared source passed preflight")
				}
			} else {
				if err := tx.armRecovery(); err != nil {
					t.Fatal(err)
				}
				if mode == "crash" {
					tx.AfterReplace = func(int) error { return errors.New("power loss") }
				}
				if err := tx.Apply(); (err != nil) != (mode == "crash") {
					t.Fatalf("apply: %v", err)
				}
				if mode == "commit" {
					if err := tx.Commit(); err != nil {
						t.Fatal(err)
					}
					mustText(t, items[0].Target, "new hypomux.exe")
					mustText(t, items[1].Target, "new hypomux.exe")
					a, err := os.Stat(items[0].Target)
					if err != nil {
						t.Fatal(err)
					}
					b, err := os.Stat(items[1].Target)
					if err != nil || os.SameFile(a, b) {
						t.Fatal("installed targets must remain separate files")
					}
				}
			}
			restarted := Transaction{Root: tx.Root, MarkerPath: tx.MarkerPath, Platform: p}
			if err := restarted.Recover(); err != nil {
				t.Fatal(err)
			}
			if mode != "commit" {
				assertRestored(t, items, p)
			}
			noCopies(t, tx)
			if j, err := tx.load(); err != nil || j.Version != 1 {
				t.Fatalf("terminal journal must be readable by old installers: %+v %v", j, err)
			}
		})
	}
}

type stagingFault struct {
	*fakePlatform
	fault func() error
}

func (p stagingFault) SnapshotFiles() []string { return []string{"registry-0.reg"} }

func (p stagingFault) Snapshot(root string) (json.RawMessage, error) {
	if err := p.fault(); err != nil {
		return nil, err
	}
	return p.fakePlatform.Snapshot(root)
}

func TestFailedBeginReleasesPartialCopies(t *testing.T) {
	for _, mode := range []string{"snapshot", "missing-source", "changed-source", "marker"} {
		t.Run(mode, func(t *testing.T) {
			tx, items, p := fixture(t)
			tx.MarkerPath = filepath.Join(filepath.Dir(tx.Root), "setup.pending")
			mustWrite(t, filepath.Join(tx.Root, "user.txt"), "untouched")
			tx.Platform = stagingFault{p, func() error {
				switch mode {
				case "snapshot":
					mustWrite(t, filepath.Join(tx.Root, "registry-0.reg"), "incomplete")
					return errors.New("cannot query service")
				case "missing-source":
					return os.Remove(items[2].Source)
				case "changed-source":
					mustWrite(t, items[2].Source, "independent change")
				case "marker":
					tx.MarkerPath = filepath.Join(tx.Root, "missing-parent", "setup.pending")
				}
				return nil
			}}
			if err := tx.Begin(items); err == nil {
				t.Fatal("fault was ignored")
			}
			noCopies(t, tx)
			if _, err := os.Stat(filepath.Join(tx.Root, "registry-0.reg")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("partial registry export survived failure")
			}
			if err := tx.Recover(); err != nil || p.stops != 0 {
				t.Fatalf("unexpected recovery: %v, stops=%d", err, p.stops)
			}
			assertRestored(t, items, p)
			mustText(t, filepath.Join(tx.Root, "user.txt"), "untouched")
			tx.Platform, tx.MarkerPath = p, ""
			mustWrite(t, items[2].Source, "new new.dll")
			if err := tx.Begin(items); err != nil {
				t.Fatalf("retry after failed staging: %v", err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			noCopies(t, tx)
		})
	}
}

func TestInterruptedCopyRecoversWithoutLookingAtTargets(t *testing.T) {
	tx, items, p := fixture(t)
	if err := tx.Begin(items); err != nil {
		t.Fatal(err)
	}
	j, err := tx.load()
	if err != nil {
		t.Fatal(err)
	}
	j.Phase = "staging"
	if err := tx.save(j); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(tx.Root, "new-1"), "partial")
	if err := os.Remove(filepath.Join(tx.Root, "new-2")); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, items[0].Target, "independent update")
	p.root = t.TempDir() // Old drive unavailable.
	next := &Transaction{Root: tx.Root, Platform: p}
	if err := next.Recover(); err != nil || p.stops != 0 {
		t.Fatalf("staging recovery: %v, stops=%d", err, p.stops)
	}
	mustText(t, items[0].Target, "independent update")
	noCopies(t, tx)
}

func TestStagingNeverOverwritesUnclaimedFiles(t *testing.T) {
	for _, name := range []string{"new-0", "old-1", "registry-0.reg"} {
		t.Run(name, func(t *testing.T) {
			tx, items, p := fixture(t)
			tx.Platform = stagingFault{p, func() error { return nil }}
			path := filepath.Join(tx.Root, name)
			mustWrite(t, path, "unclaimed")
			if err := tx.Begin(items); err == nil || p.stops != 0 {
				t.Fatal("accepted an occupied staging slot")
			}
			mustText(t, path, "unclaimed")
			assertRestored(t, items, p)
		})
	}
}

func TestJournalRejectsUnsafeSharing(t *testing.T) {
	for _, mode := range []string{"different-digest", "forward", "escape", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			tx, items, p := fixture(t)
			if err := tx.Begin(items); err != nil {
				t.Fatal(err)
			}
			j, err := tx.load()
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "different-digest":
				j.Items[1].Staged = j.Items[0].Staged
			case "forward":
				j.Items[0].Staged, j.Items[0].Hash = j.Items[1].Staged, j.Items[1].Hash
			case "escape":
				j.Items[0].Staged = "../unrelated"
			case "legacy":
				j.Version = 1
				j.Items[1].Staged, j.Items[1].Hash = j.Items[0].Staged, j.Items[0].Hash
			}
			if err := tx.save(j); err != nil {
				t.Fatal(err)
			}
			if err := tx.Recover(); err == nil || p.stops != 0 {
				t.Fatal("invalid journal accepted")
			}
			mustText(t, filepath.Join(tx.Root, "old-1"), "old core.exe")
		})
	}
}

func TestLegacyApplyingJournalCanStillRollBack(t *testing.T) {
	tx, items, p := fixture(t)
	if err := tx.Begin(items); err != nil {
		t.Fatal(err)
	}
	if err := tx.Apply(); err != nil {
		t.Fatal(err)
	}
	j, err := tx.load()
	if err != nil {
		t.Fatal(err)
	}
	j.Version = 1
	if err := tx.save(j); err != nil {
		t.Fatal(err)
	}
	if err := tx.Recover(); err != nil {
		t.Fatal(err)
	}
	assertRestored(t, items, p)
	noCopies(t, tx)
}
