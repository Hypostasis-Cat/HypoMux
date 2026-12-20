package services

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
)

func allowedExits(settings AppSettings) []string {
	return uniqueNonEmpty(append(append([]string(nil), settings.AllowedAdapterIDs...), settings.SelectedAdapterIDs...))
}

// PinIdentities is called by the single profile owner on startup. Old
// configurations stored aliases. Migrate only one-to-one matches and never
// remap a previously pinned GUID to another device with the same alias.
func (s *AdapterService) PinIdentities() error {
	return s.settings.pinIdentities(adapterPlatformMetadata())
}

func (s *SettingsService) pinIdentities(inventory map[int]adapterMetadata) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := cloneSettings(s.settings)
	resolveAdapterAliases(&next, inventory)
	if reflect.DeepEqual(cloneSettings(next), cloneSettings(s.settings)) {
		return nil
	}
	// Preserve even fields understood only by an earlier version.
	backup := s.path + ".pre-identity"
	if _, err := os.Lstat(backup); errors.Is(err, os.ErrNotExist) {
		old, err := os.ReadFile(s.path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil {
			if err = atomicWriteFile(backup, old, 0600); err != nil {
				return fmt.Errorf("保留原配置失败：%w", err)
			}
		}
	} else if err != nil {
		return err
	}
	return s.commitLocked(next)
}

func resolveAdapterAliases(next *AppSettings, inventory map[int]adapterMetadata) {
	aliases := map[string]string{}
	for _, nic := range inventory {
		alias := strings.ToLower(strings.TrimSpace(nic.Alias))
		if alias == "" || nic.StableID == "" || strings.HasPrefix(alias, "{") {
			continue
		}
		if old, ok := aliases[alias]; ok && old != nic.StableID {
			aliases[alias] = "" // ambiguous, including across IPv4 and IPv6 indexes
		} else {
			aliases[alias] = nic.StableID
		}
	}
	if len(aliases) == 0 {
		return
	}
	resolve := func(value string) string {
		if stable := aliases[strings.ToLower(strings.TrimSpace(value))]; stable != "" {
			return stable
		}
		return value
	}
	outbound := func(value string) string {
		if strings.HasPrefix(value, "nic_") && value != "nic_ethernet" && value != "nic_wifi" {
			return "nic_" + resolve(strings.TrimPrefix(value, "nic_"))
		}
		return value
	}
	for i, id := range next.AllowedAdapterIDs {
		next.AllowedAdapterIDs[i] = resolve(id)
	}
	for i, id := range next.SelectedAdapterIDs {
		next.SelectedAdapterIDs[i] = resolve(id)
	}
	for id, weight := range next.AdapterWeights {
		if stable := resolve(id); stable != id {
			if _, ok := next.AdapterWeights[stable]; !ok {
				next.AdapterWeights[stable] = weight
			}
			delete(next.AdapterWeights, id)
		}
	}
	next.DNSAdapterID = resolve(next.DNSAdapterID)
	next.DefaultOutbound = outbound(next.DefaultOutbound)
	for i, rule := range next.RoutingRules {
		next.RoutingRules[i].Outbound = outbound(rule.Outbound)
	}
	for i, set := range next.RuleSets {
		next.RuleSets[i].Outbound = outbound(set.Outbound)
	}
	next.SelectedAdapterIDs = uniqueNonEmpty(next.SelectedAdapterIDs)
	next.AllowedAdapterIDs = allowedExits(*next)
}
