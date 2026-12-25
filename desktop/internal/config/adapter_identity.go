package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/storage"
)

func AllowedExits(settings Profile) []string {
	return UniqueNonEmpty(append(append([]string(nil), settings.AllowedAdapterIDs...), settings.SelectedAdapterIDs...))
}

func (s *Store) PinIdentities(inventory map[int]adapters.Metadata) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	next := Clone(s.settings)
	resolveAdapterAliases(&next, inventory)
	if s.revisions.advance(s.settings, next) == s.revisions {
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
			if err = storage.WriteVerifiedFile(backup, old, 0600); err != nil {
				return fmt.Errorf("保留原配置失败：%w", err)
			}
		}
	} else if err != nil {
		return err
	}
	return s.commitLocked(next)
}

func resolveAdapterAliases(next *Profile, inventory map[int]adapters.Metadata) {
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
	if len(next.AdapterDNS) > 0 {
		merged := map[string]*AdapterDNSConfig{}
		order := []string{}
		for _, entry := range next.AdapterDNS {
			id := resolve(entry.AdapterID)
			if id == "" {
				continue
			}
			existing, ok := merged[id]
			if !ok {
				merged[id] = &AdapterDNSConfig{
					AdapterID: id,
					Domains:   append([]string(nil), entry.Domains...),
					Servers:   append([]string(nil), entry.Servers...),
				}
				order = append(order, id)
				continue
			}
			existing.Domains = append(existing.Domains, entry.Domains...)
			existing.Servers = append(existing.Servers, entry.Servers...)
		}
		entries := make([]AdapterDNSConfig, 0, len(order))
		for _, id := range order {
			entries = append(entries, *merged[id])
		}
		next.AdapterDNS = normalizeAdapterDNS(entries)
	}
	next.DefaultOutbound = outbound(next.DefaultOutbound)
	for i, rule := range next.RoutingRules {
		next.RoutingRules[i].Outbound = outbound(rule.Outbound)
	}
	for i, set := range next.RuleSets {
		next.RuleSets[i].Outbound = outbound(set.Outbound)
	}
	next.SelectedAdapterIDs = UniqueNonEmpty(next.SelectedAdapterIDs)
	next.AllowedAdapterIDs = AllowedExits(*next)
}
