package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func (s *Store) reload() error {
	s.writer.Lock()
	defer s.writer.Unlock()
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		legacyPath, pathErr := legacyConfigPath()
		if pathErr != nil {
			return nil
		}
		legacyData, legacyErr := os.ReadFile(legacyPath)
		if errors.Is(legacyErr, os.ErrNotExist) {
			return nil
		}
		if legacyErr != nil {
			s.loadErrorPath = legacyPath
			return fmt.Errorf("无法读取旧版配置：%w", legacyErr)
		}
		migrated, migrationErr := DecodeLegacy(legacyData)
		if migrationErr != nil {
			s.loadErrorPath = legacyPath
			return fmt.Errorf("旧配置迁移未完成，原文件未修改；可修复下述配置，或备份并重命名此旧文件后使用默认设置启动：%w", migrationErr)
		}
		return s.commitProfileLocked(migrated, MigrationStatus{
			CloseBehaviorMigrated: true,
			LegacyFound:           true, Applied: true, LegacyPath: legacyPath,
			Message: "首次启动已迁移旧版网络配置与分流规则，原文件保持不变",
		})
	}
	if err != nil {
		return fmt.Errorf("读取设置失败：%w", err)
	}
	disk, err := decodeProfile(data)
	if err != nil {
		return err
	}
	status := MigrationStatus{CloseBehaviorMigrated: disk.CloseBehaviorMigrated}
	if record := disk.Rollback; record != nil {
		status.Applied = true
		status.Message = "已迁移旧版配置，可回滚至迁移前的设置"
		switch record.Backup {
		case "defaults":
			status.Message = "首次启动已迁移旧版配置，回滚将恢复默认设置"
		case backupSlotA, backupSlotB:
			if len(record.Digest) != sha256.Size*2 {
				return errors.New("迁移前备份校验信息无效")
			}
			status.BackupPath = filepath.Join(filepath.Dir(s.path), record.Backup)
			if len(record.Sources) > routing.RuleSetMaxCount {
				return errors.New("迁移前规则集备份数量无效")
			}
			status.record = record
		default:
			return errors.New("无法识别迁移前备份位置")
		}
	}
	s.diskDigest, s.unversioned = profileDigest(data), disk.Format == ""
	s.settings, s.revisions, s.migration = disk.Profile, disk.Revisions, status
	s.manualRevision, s.subscriptionRevision = disk.Revisions.Routing, disk.Revisions.Routing
	return nil
}

// Apply identical compatibility defaults to normal startup and rollback.
func decodeProfile(data []byte) (profileFile, error) {
	var disk profileFile
	if err := json.Unmarshal(data, &disk); err != nil {
		return profileFile{}, fmt.Errorf("设置文件格式无效：%w", err)
	}
	loaded := disk.Profile
	if err := loaded.Local.Validate(loaded.DefaultOutbound); err != nil {
		return profileFile{}, err
	}
	defaults := Defaults()
	var err error
	loaded.DefaultOutbound, err = NormalizeDefaultOutbound(loaded.DefaultOutbound)
	if err != nil {
		return profileFile{}, err
	}
	storedFields, err := jsonobject.FoldedFields(data)
	if err != nil {
		return profileFile{}, fmt.Errorf("设置文件无效：%w", err)
	}
	if err := validateProfileFields(storedFields); err != nil {
		return profileFile{}, fmt.Errorf("设置文件无效：%w", err)
	}
	// Earlier releases wrote the same flat fields without an envelope.
	// Reject incomplete and future format markers before applying defaults.
	_, hasFormat := storedFields["profile_format"]
	_, hasVersion := storedFields["profile_version"]
	if (hasFormat || hasVersion) && (disk.Format != profileFormat || disk.Version != profileVersion) {
		return profileFile{}, fmt.Errorf("不支持的设置文件格式或版本：%q / %d", disk.Format, disk.Version)
	}
	// Early v1 profiles did not record the notice. A defaults rollback was
	// used on first-launch migration. A manual import can also have no prior
	// file, so current writers explicitly persist false in that case.
	_, hasCloseNotice := storedFields["close_behavior_migrated"]
	if !hasFormat || (!hasCloseNotice && disk.Rollback != nil && disk.Rollback.Backup == "defaults") {
		disk.CloseBehaviorMigrated = true
	}
	// The option was introduced after proxy mode already took ownership by
	// default. Preserve that behaviour for settings files written by older
	// versions while still allowing an explicitly persisted false value.
	if _, exists := storedFields["system_proxy_takeover"]; !exists {
		loaded.SystemProxyTakeover = defaults.SystemProxyTakeover
	}
	if _, exists := storedFields["hide_virtual_adapters"]; !exists {
		loaded.HideVirtualAdapters = defaults.HideVirtualAdapters
	}
	if loaded.Mode == "" {
		loaded.Mode = defaults.Mode
	}
	if loaded.SOCKSPort == 0 {
		loaded.SOCKSPort = defaults.SOCKSPort
	}
	if loaded.HTTPPort == 0 {
		loaded.HTTPPort = defaults.HTTPPort
	}
	if loaded.DNSServer == "" {
		loaded.DNSServer = defaults.DNSServer
	}
	if loaded.DNSPolicy == "" {
		loaded.DNSPolicy = defaults.DNSPolicy
	}
	if loaded.DNSEgressMode == "" {
		loaded.DNSEgressMode = defaults.DNSEgressMode
	}
	if stack, err := NormalizeTUNStack(loaded.TUNStack); err == nil {
		loaded.TUNStack = stack
	} else {
		loaded.TUNStack = defaults.TUNStack
	}
	loaded.DNSAdapterID = strings.TrimSpace(loaded.DNSAdapterID)
	if loaded.Language != "zh" && loaded.Language != "en" {
		loaded.Language = defaults.Language
	}
	if !validRateSource(loaded.ProxyRateSource, false) {
		loaded.ProxyRateSource = ""
	}
	if !validRateSource(loaded.TUNRateSource, true) {
		loaded.TUNRateSource = ""
	}
	if loaded.UpdateChannel != "stable" && loaded.UpdateChannel != "preview" {
		loaded.UpdateChannel = "stable"
	}
	if loaded.AdapterWeights == nil {
		loaded.AdapterWeights = map[string]int{}
	}
	if loaded.RoutingRules == nil {
		loaded.RoutingRules = []routing.Rule{}
	}
	if loaded.RuleSets == nil {
		loaded.RuleSets = []routing.RuleSet{}
	}
	if loaded.WFPCompatibility.Status != "failed" &&
		loaded.WFPCompatibility.Status != "healthy" {
		loaded.WFPCompatibility = WFPCompatibilityState{}
	} else {
		loaded.WFPCompatibility.Fingerprint = limitSettingText(
			loaded.WFPCompatibility.Fingerprint,
			512,
		)
		loaded.WFPCompatibility.Detail = limitSettingText(
			loaded.WFPCompatibility.Detail,
			1024,
		)
	}
	for id, weight := range loaded.AdapterWeights {
		if weight < AdapterWeightMin || weight > AdapterWeightMax {
			loaded.AdapterWeights[id] = AdapterWeightDefault
		}
	}
	loaded, err = normalizeDNSSettings(loaded)
	if err != nil {
		return profileFile{}, fmt.Errorf("DNS 设置无效：%w", err)
	}
	loaded.SelectedAdapterIDs = UniqueNonEmpty(loaded.SelectedAdapterIDs)
	loaded.AllowedAdapterIDs = AllowedExits(loaded)
	loaded.RoutingRules, err = routing.NormalizeStrict(loaded.RoutingRules)
	if err != nil {
		return profileFile{}, fmt.Errorf("分流设置无效：%w", err)
	}
	if err = Validate(loaded); err != nil {
		return profileFile{}, fmt.Errorf("设置文件校验失败：%w", err)
	}
	disk.Profile = loaded
	return disk, nil
}

func validateProfileFields(fields map[string]json.RawMessage) error {
	for _, name := range []string{"disable_external_control", "system_proxy_takeover", "autostart",
		"disable_cli_network", "disable_cli_configure", "disable_cli_probe", "disable_cli_nat", "disable_cli_hotspot",
		"auto_start_engine", "auto_connect_wifi", "close_to_tray", "strict_route", "force_tun_connectivity_bypass"} {
		if string(fields[name]) == "null" {
			return fmt.Errorf("字段 %s 不能为空", name)
		}
	}
	for _, name := range []string{"revisions", "legacy_rollback", "wfp_compatibility_state", "adapter_weights"} {
		raw := fields[name]
		if raw == nil || (string(raw) == "null" && name != "revisions") {
			continue
		}
		nested, err := jsonobject.Fields(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		for key, value := range nested {
			if string(value) == "null" && (name == "revisions" || name == "adapter_weights") {
				return fmt.Errorf("%s.%s 不能为空", name, key)
			}
		}
	}
	// Rule.UnmarshalJSON already checks each manual rule. Subscriptions use
	// plain structs, so reject duplicate keys before normalizing them too.
	if raw := fields["rule_sets"]; raw != nil {
		var sets []json.RawMessage
		if err := json.Unmarshal(raw, &sets); err != nil {
			return err
		}
		for i, set := range sets {
			if _, err := jsonobject.Fields(set); err != nil {
				return fmt.Errorf("rule_sets[%d]: %w", i, err)
			}
		}
	}
	return nil
}
