package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

type MigrationStatus struct {
	CloseBehaviorMigrated bool   `json:"close_behavior_migrated,omitempty"`
	LegacyFound           bool   `json:"legacy_found"`
	Applied               bool   `json:"applied"`
	LegacyPath            string `json:"legacy_path"`
	BackupPath            string `json:"backup_path,omitempty"`
	Message               string `json:"message"`
	record                *legacyRollback
}

// Only the Agent chooses the backup location. A profile can refer to one of
// two local slots, or to the defaults when there was no previous profile.
const (
	backupSlotA = "settings.before-legacy-migration.json"
	backupSlotB = "settings.before-legacy-migration.2.json"
)

type legacyRollback struct {
	Backup  string   `json:"backup"`
	Digest  string   `json:"sha256,omitempty"`
	Sources []string `json:"source_sha256,omitempty"`
}

func (m MigrationStatus) rollbackRecord() *legacyRollback {
	if !m.Applied {
		return nil
	}
	if m.BackupPath == "" {
		return &legacyRollback{Backup: "defaults"}
	}
	return m.record
}

func (s *Store) MigrationStatus() MigrationStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.migration
}

// MigrationCache is supplied under the publisher's exclusive lease. The store
// owns only the two rollback slots and their immutable integrity records.
type MigrationCache interface {
	BackupSources(path string, sets []routing.RuleSet) ([]string, error)
	RestoreSources(path string, sets []routing.RuleSet, digests []string) (func() error, error)
}

func (s *Store) MigrateLegacy(inventory map[int]adapters.Metadata, cache MigrationCache) (Profile, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	legacyPath, err := legacyConfigPath()
	if err != nil {
		return Profile{}, err
	}
	data, err := os.ReadFile(legacyPath)
	if err != nil {
		return Profile{}, fmt.Errorf("读取旧版配置失败：%w", err)
	}
	migrated, err := DecodeLegacy(data)
	if err != nil {
		return Profile{}, err
	}
	status := MigrationStatus{
		CloseBehaviorMigrated: s.migration.CloseBehaviorMigrated,
		LegacyFound:           true, Applied: true, LegacyPath: legacyPath,
		Message: "旧版网络配置与分流规则已迁移，原文件保持不变",
	}
	current, readErr := os.ReadFile(s.path)
	if readErr == nil {
		if profileDigest(current) != s.diskDigest {
			return Profile{}, ErrProfileChanged
		}
		// Never overwrite the rollback target of the last successful commit.
		slot := backupSlotA
		if filepath.Base(s.migration.BackupPath) == slot {
			slot = backupSlotB
		}
		status.BackupPath = filepath.Join(filepath.Dir(s.path), slot)
		status.record = &legacyRollback{Backup: slot, Digest: profileDigest(current)}
		previous, err := decodeProfile(current)
		if err != nil {
			return Profile{}, fmt.Errorf("新版配置已损坏，迁移已取消：%w", err)
		}
		if len(previous.RuleSets) > 0 {
			if cache == nil {
				return Profile{}, errors.New("无法备份订阅内容，迁移已取消")
			}
			status.record.Sources, err = cache.BackupSources(status.BackupPath, previous.RuleSets)
			if err != nil {
				return Profile{}, fmt.Errorf("备份订阅内容失败，迁移已取消：%w", err)
			}
		}
		if writeErr := storage.WriteVerifiedFile(status.BackupPath, current, 0o600); writeErr != nil {
			return Profile{}, fmt.Errorf("备份新版配置失败：%w", writeErr)
		}
	} else if !errors.Is(readErr, os.ErrNotExist) || s.diskDigest != "" || s.migration.Applied || s.revisions != (Revisions{}) {
		return Profile{}, fmt.Errorf("不能读取迁移前配置，迁移已取消：%w", readErr)
	}
	preserveLocalPreferences(&migrated, s.settings)
	resolveAdapterAliases(&migrated, inventory)
	if err := s.commitProfileLocked(migrated, status); err != nil {
		return Profile{}, err
	}
	return Clone(s.settings), nil
}

// Import and rollback both replace network data. Neither may undo subsequent
// changes to the UI, update channel, login preferences or external access.
func preserveLocalPreferences(target *Profile, current Profile) {
	target.CloseToTray = current.CloseToTray
	target.Language = current.Language
	target.ProxyRateSource, target.TUNRateSource = current.ProxyRateSource, current.TUNRateSource
	target.HideVirtualAdapters = current.HideVirtualAdapters
	target.UpdateChannel = current.UpdateChannel
	target.AutoConnectWiFi = current.AutoConnectWiFi
	target.Autostart, target.AutoStartEngine = current.Autostart, current.AutoStartEngine
	target.DisableExternalControl = current.DisableExternalControl
	target.CLIRestrictions = current.CLIRestrictions
}

func (s *Store) RollbackLegacyMigration(inventory map[int]adapters.Metadata, cache MigrationCache) (Profile, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	if !s.migration.Applied {
		return Profile{}, errors.New("当前没有可回滚的旧配置迁移")
	}
	if err := s.checkDiskProfile(); err != nil {
		return Profile{}, err
	}
	var restored Profile
	var closeBehaviorMigrated bool
	record := s.migration.record
	if s.migration.BackupPath != "" {
		data, err := os.ReadFile(s.migration.BackupPath)
		if err != nil {
			return Profile{}, fmt.Errorf("读取迁移前备份失败：%w", err)
		}
		if record != nil && profileDigest(data) != record.Digest {
			return Profile{}, errors.New("迁移前备份已改变，已保留当前配置")
		}
		disk, err := decodeProfile(data)
		if err != nil {
			return Profile{}, fmt.Errorf("迁移前备份格式无效：%w", err)
		}
		restored = disk.Profile
		closeBehaviorMigrated = disk.CloseBehaviorMigrated
	} else {
		restored = Defaults()
	}
	preserveLocalPreferences(&restored, s.settings)
	resolveAdapterAliases(&restored, inventory)
	status := MigrationStatus{
		CloseBehaviorMigrated: closeBehaviorMigrated,
		LegacyFound:           s.migration.LegacyFound, LegacyPath: s.migration.LegacyPath,
		Message: "已回滚迁移结果，旧版配置文件未删除",
	}
	var undo func() error
	if record != nil && len(record.Sources) > 0 {
		if cache == nil || len(record.Sources) != len(restored.RuleSets) {
			return Profile{}, errors.New("无法还原迁移前订阅，已保留当前配置")
		}
		for i, digest := range record.Sources {
			if digest == "" {
				restored.RuleSets[i].PendingDownload = true
			}
		}
		var err error
		undo, err = cache.RestoreSources(s.migration.BackupPath, restored.RuleSets, record.Sources)
		if err != nil {
			return Profile{}, fmt.Errorf("无法还原迁移前订阅，已保留当前配置：%w", err)
		}
	}
	if err := s.commitProfileLocked(restored, status); err != nil {
		if undo != nil {
			err = errors.Join(err, undo())
		}
		return Profile{}, err
	}
	return Clone(s.settings), nil
}

func (s *Store) inspectLegacyConfig() {
	legacyPath, err := legacyConfigPath()
	if err != nil {
		return
	}
	if info, statErr := os.Stat(legacyPath); statErr == nil && !info.IsDir() {
		s.writer.Lock()
		s.migration.LegacyFound = true
		s.migration.LegacyPath = legacyPath
		if s.migration.Message == "" {
			s.migration.Message = "检测到 HypoMux v2.x 配置，可手动迁移"
		}
		s.writer.Unlock()
	}
}

func legacyConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".hypomux", "config.json"), nil
}

func DecodeLegacy(data []byte) (Profile, error) {
	raw, err := jsonobject.FoldedFields(data)
	if err != nil {
		return Profile{}, fmt.Errorf("旧版配置格式无效：%w", err)
	}
	result := Defaults()
	// A first-launch import can contain an explicit v2 UI preference.
	// Unsupported legacy values should not block migration.
	var language string
	if json.Unmarshal(raw["language"], &language) == nil && (language == "zh" || language == "en") {
		result.Language = language
	}
	var decodeErr error
	decode := func(key string, target any) {
		if payload := raw[key]; payload != nil && decodeErr == nil {
			if err := json.Unmarshal(payload, target); err != nil {
				decodeErr = fmt.Errorf("旧版配置字段 %s 格式无效：%w", key, err)
			}
		}
	}
	decode("run_mode", &result.Mode)
	decode("selected_adapters", &result.SelectedAdapterIDs)
	decode("socks_port", &result.SOCKSPort)
	decode("http_port", &result.HTTPPort)
	decode("weighted_scheduler", &result.Weighted)
	decode("close_to_tray", &result.CloseToTray)
	decode("system_proxy_takeover", &result.SystemProxyTakeover)
	decode("wfp_strict_route", &result.StrictRoute)
	decode("wfp_compatibility_state", &result.WFPCompatibility)
	decode("force_tun_connectivity_bypass", &result.ForceTUNBypass)
	decode("blocked_domain_bypass", &result.BlockedDomainBypass)
	decode("blocked_domain_expiry", &result.BlockedDomainExpiry)
	decode("dns_server", &result.DNSServer)
	decode("doh_provider", &result.DNSPolicy)
	decode("nic_bandwidth_limits", &result.AdapterWeights)
	if decodeErr != nil {
		return Profile{}, decodeErr
	}
	// Legacy profiles used null for a missing optional rule list.
	if payload := raw["routing_rules"]; payload != nil && string(payload) != "null" {
		rules, err := routing.ParseJSON(payload)
		if err != nil {
			return Profile{}, fmt.Errorf("旧版分流规则迁移失败：%w", err)
		}
		result.RoutingRules = rules
	}
	if err := Validate(result); err != nil {
		return Profile{}, fmt.Errorf("旧版配置校验失败：%w", err)
	}
	return result, nil
}
