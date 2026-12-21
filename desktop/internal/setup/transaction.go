// Package setup owns the durable file transaction used by the Windows installer.
// The UI and legacy migration code must not delete its journal or backups.
package setup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
)

type Item struct {
	Target string
	Source string
}
type Entry struct {
	Target   string
	Existed  bool
	Backup   string
	OldHash  string
	Staged   string
	Hash     string
	Metadata json.RawMessage
}
type Journal struct {
	Version int
	Phase   string
	Items   []Entry
	System  json.RawMessage
	Created time.Time
}

// Platform is deliberately injectable: fault tests never touch real services.
type Platform interface {
	Snapshot(string) (json.RawMessage, error)
	ValidateRecovery(string, *Journal) error
	CleanupSnapshot(string, json.RawMessage)
	Quiesce() error
	Restore(string, json.RawMessage) error
	Metadata(string) (json.RawMessage, error)
	RestoreMetadata(string, json.RawMessage) error
	PrepareTarget(string) error
	ValidateTarget(string) error
	PreflightTargets([]string) error
}
type Transaction struct {
	Root         string
	MarkerPath   string
	Platform     Platform
	BeforeCommit func(*Journal) error
	AfterReplace func(int) error
}

// Bounded so a genuinely running sidecar still fails well inside the NSIS
// helper timeout instead of hanging the installer.
var (
	errNoJournal      = errors.New("setup journal does not exist")
	lockRetryWindow   = 20 * time.Second
	lockRetryInterval = 250 * time.Millisecond
)

func retryTransientLock(op func() error) error {
	deadline := time.Now().Add(lockRetryWindow)
	for {
		err := op()
		if err == nil || !isTransientLock(err) || !time.Now().Before(deadline) {
			return err
		}
		time.Sleep(lockRetryInterval)
	}
}

func hashFile(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	return hashContents(f)
}

func hashContents(r io.Reader) (string, error) {
	h := sha256.New()
	if _, e := io.Copy(h, r); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func copyFile(src, dst string) error {
	in, e := os.Open(src)
	if e != nil {
		return e
	}
	defer in.Close()
	if e = os.MkdirAll(filepath.Dir(dst), 0700); e != nil {
		return e
	}
	flags := os.O_TRUNC | os.O_WRONLY
	if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
		flags |= os.O_CREATE | os.O_EXCL
	} else if err != nil {
		return err
	}
	out, e := os.OpenFile(dst, flags, 0600)
	if e != nil {
		return e
	}
	_, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	return errors.Join(copyErr, syncErr, closeErr)
}
func (t *Transaction) log(message string) {
	f, e := os.OpenFile(filepath.Join(t.Root, "setup.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e == nil {
		fmt.Fprintf(f, "%s %s\n", time.Now().Format(time.RFC3339), message)
		_ = f.Sync()
		_ = f.Close()
	}
}
func (t *Transaction) save(j *Journal) error {
	b, e := json.MarshalIndent(j, "", "  ")
	if e != nil {
		return e
	}
	path := filepath.Join(t.Root, "journal.json")
	f, e := os.OpenFile(path+".new", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, we := f.Write(b)
	se := f.Sync()
	ce := f.Close()
	if e = errors.Join(we, se, ce); e != nil {
		return e
	}
	if err := os.Rename(path+".new", path); err != nil {
		return err
	}
	// A staged journal is durable before its marker becomes visible. No
	// service, registration or file mutation may begin until both exist.
	if j.Phase == "committed" || j.Phase == "rolled-back" {
		return t.clearMarker()
	}
	return t.ensureMarker()
}

func (t *Transaction) ensureMarker() error {
	if t.MarkerPath == "" {
		return nil
	}
	f, err := os.OpenFile(t.MarkerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		info, err := os.Lstat(t.MarkerPath)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("invalid pending setup marker")
		}
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func (t *Transaction) clearMarker() error {
	if t.MarkerPath == "" {
		return nil
	}
	if err := os.Remove(t.MarkerPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear pending setup marker: %w", err)
	}
	return nil
}
func (t *Transaction) load() (*Journal, error) {
	f, e := os.Open(filepath.Join(t.Root, "journal.json"))
	if errors.Is(e, os.ErrNotExist) {
		// A missing target reported during validation is a different failure.
		return nil, errNoJournal
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	var j Journal
	info, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if info.Size() > 4<<20 {
		return nil, errors.New("oversized setup journal")
	}
	raw, e := io.ReadAll(io.LimitReader(f, (4<<20)+1))
	if e != nil {
		return nil, e
	}
	if len(raw) > 4<<20 {
		return nil, errors.New("oversized setup journal")
	}
	fields, e := journalFields(raw, "Version", "Phase", "Items", "System", "Created")
	if e != nil {
		return nil, e
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e = d.Decode(&j); e != nil {
		return nil, e
	}
	if j.Version != 1 || j.Created.IsZero() || len(j.Items) == 0 || len(j.Items) > 64 {
		return nil, errors.New("unsupported setup journal")
	}
	switch j.Phase {
	case "staged", "prepared", "applying", "rolling-back", "committed", "rolled-back":
	default:
		return nil, errors.New("invalid setup phase")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(fields["Items"], &items); err != nil || len(items) != len(j.Items) {
		return nil, errors.New("invalid recovery file list")
	}
	seen := map[string]bool{}
	for i, v := range j.Items {
		if _, err := journalFields(items[i], "Target", "Existed", "Backup", "OldHash", "Staged", "Hash"); err != nil {
			return nil, err
		}
		if v.Target == "" || v.Existed != (v.OldHash != "") || (v.Staged == "") != (v.Hash == "") ||
			(!v.Existed && len(v.Metadata) > 0 && string(v.Metadata) != "null") {
			return nil, errors.New("inconsistent recovery file record")
		}
		key := strings.ToLower(filepath.Clean(v.Target))
		if seen[key] {
			return nil, errors.New("duplicate recovery target")
		}
		seen[key] = true
		// Completed journals only clean their own backups. An old destination
		// can have been removed, moved, or disconnected since installation.
		if j.Phase != "staged" && j.Phase != "committed" && j.Phase != "rolled-back" {
			if e = t.Platform.ValidateTarget(v.Target); e != nil {
				return nil, e
			}
		}
		if v.Backup != fmt.Sprintf("old-%d", i) || (v.Staged != "" && v.Staged != fmt.Sprintf("new-%d", i)) {
			return nil, errors.New("invalid backup path")
		}
	}
	return &j, nil
}

// Missing booleans must not silently become false. In particular, Existed
// and Exists distinguish a restoration from a deletion during rollback.
func journalFields(raw []byte, required ...string) (map[string]json.RawMessage, error) {
	fields, err := jsonobject.Fields(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid setup record: %w", err)
	}
	for _, key := range required {
		if value := fields[key]; len(value) == 0 || string(value) == "null" {
			return nil, fmt.Errorf("missing setup field: %s", key)
		}
	}
	return fields, nil
}

// Begin validates and stages every file before persisting the journal.
// No target files or services are changed while preparing the transaction.
func (t *Transaction) Begin(items []Item) error {
	if err := t.Recover(); err != nil {
		return err
	}
	if len(items) == 0 || len(items) > 64 {
		return errors.New("invalid payload plan")
	}
	j := &Journal{Version: 1, Phase: "staged", Created: time.Now()}
	seen := map[string]bool{}
	for i, item := range items {
		if err := t.Platform.ValidateTarget(item.Target); err != nil {
			return err
		}
		key := strings.ToLower(filepath.Clean(item.Target))
		if seen[key] {
			return fmt.Errorf("duplicate target %s", item.Target)
		}
		seen[key] = true
		entry := Entry{Target: item.Target, Backup: fmt.Sprintf("old-%d", i)}
		info, err := os.Lstat(item.Target)
		if err == nil {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("target is not a regular file: %s", item.Target)
			}
			entry.Existed = true
			if entry.Metadata, err = t.Platform.Metadata(item.Target); err != nil {
				return err
			}
			if entry.OldHash, err = hashFile(item.Target); err != nil {
				return err
			}
			if err = copyFile(item.Target, filepath.Join(t.Root, entry.Backup)); err != nil {
				return err
			}
			h, err := hashFile(filepath.Join(t.Root, entry.Backup))
			if err != nil || h != entry.OldHash {
				return fmt.Errorf("backup verification failed for %s: %w", item.Target, err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if item.Source != "" {
			info, err := os.Lstat(item.Source)
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("invalid payload %s", item.Source)
			}
			entry.Staged = fmt.Sprintf("new-%d", i)
			if entry.Hash, err = hashFile(item.Source); err != nil {
				return err
			}
			if err = copyFile(item.Source, filepath.Join(t.Root, entry.Staged)); err != nil {
				return err
			}
			h, err := hashFile(filepath.Join(t.Root, entry.Staged))
			if err != nil || h != entry.Hash {
				return fmt.Errorf("payload verification failed: %s", item.Source)
			}
		}
		j.Items = append(j.Items, entry)
	}
	state, err := t.Platform.Snapshot(t.Root)
	if err != nil {
		return err
	}
	j.System = state
	if err = t.save(j); err != nil {
		return err
	}
	t.log("staged")
	return nil
}

// NSIS closes running clients after Begin, then stops services and recovers
// legacy networking before Apply. Arm rollback just before those first edits.
// Legacy "prepared" journals may already have stopped a running service.
func (t *Transaction) armRecovery() error {
	j, err := t.load()
	if err != nil {
		return err
	}
	if j.Phase != "staged" {
		return fmt.Errorf("cannot arm recovery in phase %s", j.Phase)
	}
	if err := t.checkFiles(j, true); err != nil {
		return err
	}
	j.Phase = "prepared"
	return t.save(j)
}

// Check the complete rollback set before changing the service or any target.
// Rollback itself must be possible with a damaged or missing new payload.
func (t *Transaction) checkFiles(j *Journal, installing bool) error {
	for _, e := range j.Items {
		if e.Existed {
			h, err := hashFile(filepath.Join(t.Root, e.Backup))
			if err != nil || h != e.OldHash {
				return fmt.Errorf("backup damaged; recovery retained at %s", t.Root)
			}
		}
		if installing && j.Phase == "staged" {
			if err := t.Platform.ValidateTarget(e.Target); err != nil {
				return err
			}
			if e.Existed {
				if h, err := hashFile(e.Target); err != nil || h != e.OldHash {
					return fmt.Errorf("target changed during staging: %s", e.Target)
				}
			} else if _, err := os.Lstat(e.Target); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("new target appeared during staging: %s", e.Target)
			}
		}
		if installing && e.Staged != "" {
			h, err := hashFile(filepath.Join(t.Root, e.Staged))
			if err != nil || h != e.Hash {
				return fmt.Errorf("staged payload damaged: %s", e.Target)
			}
		}
	}
	return t.Platform.ValidateRecovery(t.Root, j)
}

func (t *Transaction) Apply() error {
	j, err := t.load()
	if err != nil {
		return err
	}
	if j.Phase != "staged" && j.Phase != "prepared" {
		return fmt.Errorf("cannot apply phase %s", j.Phase)
	}
	if err = t.checkFiles(j, true); err != nil {
		return err
	}
	j.Phase = "applying"
	if err = t.save(j); err != nil {
		return err
	}
	t.log("applying")
	if err = t.Platform.Quiesce(); err != nil {
		return err
	}
	var targets []string
	unchanged := make([]bool, len(j.Items))
	for i, e := range j.Items {
		if e.Staged == "" {
			continue
		}
		// Sidecars are often byte-identical between releases. Rewriting them
		// only adds a lock window; Commit still verifies the final hash.
		if e.Existed && e.OldHash == e.Hash {
			if h, he := hashFile(e.Target); he == nil && h == e.Hash {
				unchanged[i] = true
				continue
			}
		}
		targets = append(targets, e.Target)
	}
	// A locked sidecar must fail before even the desktop/Core are replaced.
	if err = t.Platform.PreflightTargets(targets); err != nil {
		return fmt.Errorf("payload replacement preflight: %w", err)
	}
	for i, e := range j.Items {
		if e.Staged == "" {
			continue
		}
		if err = t.Platform.ValidateTarget(e.Target); err != nil {
			return err
		}
		if err = t.Platform.PrepareTarget(e.Target); err != nil {
			return err
		}
		if unchanged[i] {
			t.log("unchanged " + e.Target)
			continue
		}
		staged := filepath.Join(t.Root, e.Staged)
		if err = retryTransientLock(func() error { return copyFile(staged, e.Target) }); err != nil {
			return fmt.Errorf("replace %s: %w", e.Target, err)
		}
		// PrepareTarget also applies the protected service-file ACL after creation.
		if err = t.Platform.PrepareTarget(e.Target); err != nil {
			return err
		}
		t.log("replaced " + e.Target)
		if t.AfterReplace != nil {
			if err = t.AfterReplace(i); err != nil {
				return err
			}
		}
	}
	return nil
}
func (t *Transaction) Commit() error {
	j, err := t.load()
	if err != nil {
		return err
	}
	if j.Phase != "applying" {
		return fmt.Errorf("cannot commit phase %s", j.Phase)
	}
	for _, e := range j.Items {
		if e.Staged != "" {
			h, err := hashFile(e.Target)
			if err != nil || h != e.Hash {
				return fmt.Errorf("installed payload verification failed: %s", e.Target)
			}
		}
	}
	if t.BeforeCommit != nil {
		if err := t.BeforeCommit(j); err != nil {
			return err
		}
	}
	j.Phase = "committed"
	if err = t.save(j); err != nil {
		return err
	}
	t.log("committed")
	// Cleanup is deliberately not part of commit success. Recovery sees the
	// committed marker and never restores an old version after successful commit.
	t.cleanup(j)
	return nil
}
func (t *Transaction) Recover() error {
	return t.Rollback()
}

// A failed close may mean that another user is still using the service.
// No service or target has changed at this point. A full rollback would
// quiesce it and disrupt the very session that prevented the upgrade.
func (t *Transaction) cancelPrepared() error {
	j, err := t.load()
	if err != nil {
		return err
	}
	if j.Phase != "staged" {
		return fmt.Errorf("cannot cancel phase %s", j.Phase)
	}
	j.Phase = "rolled-back"
	if err = t.save(j); err != nil {
		return err
	}
	t.cleanup(j)
	return nil
}

func (t *Transaction) Rollback() error {
	j, err := t.load()
	if errors.Is(err, errNoJournal) {
		if t.MarkerPath != "" {
			if _, statErr := os.Lstat(t.MarkerPath); !errors.Is(statErr, os.ErrNotExist) {
				return errors.New("setup is pending but the recovery journal is missing")
			}
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("read recovery journal: %w", err)
	}
	if j.Phase == "committed" || j.Phase == "rolled-back" {
		t.cleanup(j)
		return t.clearMarker()
	}
	if j.Phase == "staged" {
		return t.cancelPrepared()
	}
	if err = t.checkFiles(j, false); err != nil {
		return err
	}
	j.Phase = "rolling-back"
	if err = t.save(j); err != nil {
		return err
	}
	t.log("rolling back")
	if err = t.Platform.Quiesce(); err != nil {
		// A stop failure can leave an otherwise untouched old service disabled.
		// Restore its configuration only when every file is still the old one.
		unchanged := true
		for _, e := range j.Items {
			if e.Existed {
				h, he := hashFile(e.Target)
				unchanged = unchanged && he == nil && h == e.OldHash
			} else {
				_, se := os.Lstat(e.Target)
				unchanged = unchanged && errors.Is(se, os.ErrNotExist)
			}
		}
		if unchanged {
			err = errors.Join(err, t.Platform.Restore(t.Root, j.System))
		}
		return err
	}
	for _, e := range j.Items {
		if err = t.Platform.ValidateTarget(e.Target); err != nil {
			return err
		}
		if e.Existed {
			h, hashErr := hashFile(e.Target)
			if hashErr != nil || h != e.OldHash {
				if err = t.Platform.PrepareTarget(e.Target); err != nil {
					return err
				}
				if err = copyFile(filepath.Join(t.Root, e.Backup), e.Target); err != nil {
					return err
				}
			}
			if err = t.Platform.RestoreMetadata(e.Target, e.Metadata); err != nil {
				return err
			}
		} else {
			if _, statErr := os.Lstat(e.Target); statErr == nil {
				if err = t.Platform.PrepareTarget(e.Target); err != nil {
					return err
				}
			}
			if err = os.Remove(e.Target); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	if err = t.Platform.Restore(t.Root, j.System); err != nil {
		return err
	}
	j.Phase = "rolled-back"
	if err = t.save(j); err != nil {
		return err
	}
	t.log("rolled back")
	t.cleanup(j)
	return nil
}
func (t *Transaction) cleanup(j *Journal) {
	// Exact journal-owned files only; never recursively delete a target folder.
	if j.Phase != "committed" && j.Phase != "rolled-back" {
		return
	}
	for _, e := range j.Items {
		if e.Existed && e.Backup != "" {
			_ = os.Remove(filepath.Join(t.Root, e.Backup))
		}
		if e.Staged != "" {
			_ = os.Remove(filepath.Join(t.Root, e.Staged))
		}
	}
	t.Platform.CleanupSnapshot(t.Root, j.System)
}
