// Package config owns the profile, migrations, version checks and durable writes.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	desktopplatform "github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

func profileDigest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

var ErrProfileChanged = errors.New("设置文件已在程序外发生变化，未覆盖文件。请核对配置后重新启动 HypoMux")

// Store is the single profile owner. Writers serialize preparation and
// persistence. Readers only take mu while copying the last durable version.
// A slow filesystem or a platform callback must not block tray/telemetry.
type Store struct {
	autostartEpoch                       uint64
	writer                               sync.Mutex
	sourceEpochs                         map[string]uint64
	manualRevision, subscriptionRevision uint64
	mu                                   sync.RWMutex
	path                                 string
	settings                             Profile
	revisions                            Revisions
	migration                            MigrationStatus
	loadErr                              error
	diskDigest                           string
	unversioned                          bool
	loadErrorPath                        string
	setAutostart                         func(bool) error
	autostartEnabled                     func() (bool, error)
}

func New() *Store {
	return Open(storage.Directory(), Autostart{})
}

// Autostart is the only external preference that needs compensation if
// persistence fails. Missing hooks use the native platform implementation.
type Autostart struct {
	Set     func(bool) error
	Enabled func() (bool, error)
}

func Open(directory string, hooks Autostart) *Store {
	if hooks.Set == nil {
		hooks.Set = desktopplatform.SetAutostart
	}
	if hooks.Enabled == nil {
		hooks.Enabled = desktopplatform.AutostartEnabled
	}
	service := &Store{
		path:             filepath.Join(directory, "settings.json"),
		setAutostart:     hooks.Set,
		autostartEnabled: hooks.Enabled,
	}
	service.settings = Defaults()
	if err := service.reload(); err != nil {
		service.loadErr = err
	}
	service.inspectLegacyConfig()
	return service
}

// StartupError reports a settings load failure without replacing the unreadable
// file with defaults. The Agent opens only the read-only repair surface.
func (s *Store) StartupError() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadErr
}

// StartupErrorPath identifies the input that actually failed, including legacy migration.
func (s *Store) StartupErrorPath() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.loadErrorPath != "" {
		return s.loadErrorPath
	}
	return s.path
}

// UsageLinks avoids cloning the routing database on every traffic sample.
func (s *Store) UsageLinks() []LocalLink {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]LocalLink(nil), s.settings.Local.Links...)
}

func (s *Store) Cached() Profile {
	profile, _ := s.Read()
	return profile
}

// Current copies only the desktop preferences, independently of rule count.
func (s *Store) Current() Settings { return s.withAutostart().Settings.clone() }

func (s *Store) Get() Profile { return Clone(s.withAutostart()) }

// Only the returned scalar fields may be changed on this shallow snapshot.
// An in-flight native registration may still be compensated after a disk
// failure. Never advertise it as durable or block reads on the callback.
func (s *Store) withAutostart() Profile {
	s.mu.RLock()
	result, epoch := s.settings, s.autostartEpoch
	s.mu.RUnlock()
	if epoch%2 == 1 {
		return result
	}
	enabled, err := s.autostartEnabled()
	s.mu.RLock()
	unchanged := s.autostartEpoch == epoch
	s.mu.RUnlock()
	if err == nil && unchanged {
		result.Autostart = enabled
		if !enabled {
			result.AutoStartEngine = false
		}
	}
	return result
}

func (s *Store) markAutostartTransition() {
	s.mu.Lock()
	s.autostartEpoch++
	s.mu.Unlock()
}

func (s *Store) ConfigPath() string {
	return s.path
}

func (s *Store) commitLocked(next Profile) error {
	return s.commitProfileLocked(next, s.migration)
}

func (s *Store) commitProfileLocked(next Profile, status MigrationStatus) error {
	strategy, err := NormalizeStrategy(next.Strategy, next.Weighted)
	if err != nil {
		return err
	}
	next.Strategy = strategy
	// Only align the flag with a weighted strategy; a non-weighted strategy may
	// keep the flag it was saved with, the same way unrelated field owners must
	// survive a scoped update untouched.
	if strategy == "weighted" {
		next.Weighted = true
	}
	if s.loadErr != nil {
		return fmt.Errorf("设置文件尚未成功加载，拒绝覆盖原文件：%w", s.loadErr)
	}
	next = Clone(next)
	next.AllowedAdapterIDs = AllowedExits(next)
	stack, err := NormalizeTUNStack(next.TUNStack)
	if err != nil {
		return err
	}
	next.TUNStack = stack
	next.DefaultOutbound, err = NormalizeDefaultOutbound(next.DefaultOutbound)
	if err != nil {
		return err
	}
	versions := s.revisions.advance(s.settings, next)
	if versions == s.revisions && status == s.migration && s.diskDigest != "" {
		return s.checkDiskProfile()
	}
	if s.unversioned {
		if err := s.backupUnversioned(); err != nil {
			return fmt.Errorf("保留旧版设置失败，未覆盖原文件：%w", err)
		}
	}
	if err := s.writeSettingsFile(profileFile{
		Profile: next, Revisions: versions, Rollback: status.rollbackRecord(),
		CloseBehaviorMigrated: status.CloseBehaviorMigrated,
	}); err != nil {
		return err
	}
	s.unversioned = false
	s.mu.Lock()
	if versions.Routing != s.revisions.Routing {
		s.advanceEdits(next, versions.Routing)
	}
	s.settings = next
	s.revisions = versions
	s.migration = status
	s.mu.Unlock()
	return nil
}

// Back up the exact original bytes once, just before the first v1 write.
// Inspection and startup by themselves must not rewrite an existing profile.
func (s *Store) backupUnversioned() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	if profileDigest(data) != s.diskDigest {
		return ErrProfileChanged
	}
	backup := s.path + ".before-v1-" + s.diskDigest[:16]
	existing, err := os.ReadFile(backup)
	if errors.Is(err, os.ErrNotExist) {
		return storage.WriteVerifiedFile(backup, data, 0600)
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(existing, data) {
		return errors.New("同名设置备份已被更改")
	}
	return nil
}

// The Agent serializes its own writers, but an editor or sync tool can still
// create, replace or delete the file while the Agent remains resident. Check
// the actual bytes, including when a revision number hasn't changed.
func (s *Store) checkDiskProfile() error {
	file, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		if s.diskDigest == "" {
			return nil
		}
		return ErrProfileChanged
	}
	if err != nil {
		return err
	}
	defer file.Close()
	if s.diskDigest == "" {
		return ErrProfileChanged
	}
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != s.diskDigest {
		return ErrProfileChanged
	}
	return nil
}

func (s *Store) writeSettingsFile(settings profileFile) error {
	settings.Format, settings.Version = profileFormat, profileVersion
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化设置失败：%w", err)
	}
	if err = storage.WriteVerifiedFileIf(s.path, data, 0o600, s.checkDiskProfile); err != nil {
		return fmt.Errorf("提交设置失败：%w", err)
	}
	s.diskDigest = profileDigest(data)
	return nil
}
