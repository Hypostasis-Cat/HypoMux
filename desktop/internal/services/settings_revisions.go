package services

import (
	"errors"
	"maps"
	"slices"
)

// The value and its revision vector share an atomic on-disk publication.
// Revisions never come from desktop request fields, even on a full migration.
type profileFile struct {
	AppSettings
	Revisions SettingsRevisions `json:"revisions"`
}

type SettingsRevisions struct {
	Network       uint64 `json:"network"`
	Scheduling    uint64 `json:"scheduling"`
	DNS           uint64 `json:"dns"`
	Routing       uint64 `json:"routing"`
	Preferences   uint64 `json:"preferences"`
	Automation    uint64 `json:"automation"`
	Compatibility uint64 `json:"compatibility"`
}

func (r SettingsRevisions) advance(a, b AppSettings) SettingsRevisions {
	if a.Mode != b.Mode || a.SOCKSPort != b.SOCKSPort || a.HTTPPort != b.HTTPPort ||
		a.SystemProxyTakeover != b.SystemProxyTakeover || a.StrictRoute != b.StrictRoute ||
		a.TUNStack != b.TUNStack || a.ForceTUNBypass != b.ForceTUNBypass ||
		a.SteamCDNEnabled != b.SteamCDNEnabled || a.BlockedDomainBypass != b.BlockedDomainBypass ||
		a.BlockedDomainExpiry != b.BlockedDomainExpiry {
		r.Network++
	}
	if effectiveSchedulingStrategy(a) != effectiveSchedulingStrategy(b) || a.Weighted != b.Weighted ||
		!slices.Equal(a.AllowedAdapterIDs, b.AllowedAdapterIDs) || !slices.Equal(a.SelectedAdapterIDs, b.SelectedAdapterIDs) ||
		!maps.Equal(a.AdapterWeights, b.AdapterWeights) {
		r.Scheduling++
	}
	if a.DNSPolicy != b.DNSPolicy || a.DNSEgressMode != b.DNSEgressMode || a.DNSAdapterID != b.DNSAdapterID ||
		a.DNSServer != b.DNSServer || !slices.Equal(a.DNSServers, b.DNSServers) ||
		!slices.Equal(a.DoHServers, b.DoHServers) || !slices.Equal(a.DoTServers, b.DoTServers) {
		r.DNS++
	}
	if a.DefaultOutbound != b.DefaultOutbound || !slices.Equal(a.RoutingMatchOrder, b.RoutingMatchOrder) ||
		!slices.Equal(a.RoutingRules, b.RoutingRules) || !slices.Equal(a.RuleSets, b.RuleSets) {
		r.Routing++
	}
	if a.CloseToTray != b.CloseToTray || a.UpdateChannel != b.UpdateChannel || a.Language != b.Language ||
		a.HideVirtualAdapters != b.HideVirtualAdapters || a.Autostart != b.Autostart ||
		a.AutoStartEngine != b.AutoStartEngine || a.AutoConnectWiFi != b.AutoConnectWiFi {
		r.Preferences++
	}
	if a.DisableExternalControl != b.DisableExternalControl {
		r.Automation++
	}
	if a.WFPCompatibility != b.WFPCompatibility {
		r.Compatibility++
	}
	return r
}

func (s *SettingsService) Read() (AppSettings, SettingsRevisions) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneSettings(s.settings), s.revisions
}
func (s *SettingsService) Revisions() SettingsRevisions {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revisions
}

// Proxy sessions don't compile TUN routing rules. Preference-only edits never
// invalidate a network transaction. Compare revisions to detect A → B → A.
func (r SettingsRevisions) SamePlan(other SettingsRevisions, mode string) bool {
	return r.Network == other.Network && r.Scheduling == other.Scheduling && r.DNS == other.DNS &&
		(mode != "tun" || (r.Routing == other.Routing && r.Compatibility == other.Compatibility))
}

var errPlanChanged = errors.New("启动期间网络配置已更改，请按最新设置重新启动")

// Commit a new mode only once startup has succeeded. Other domains are merged
// from the current record under the same lock that validates the read set.
func (s *SettingsService) commitStart(expected SettingsRevisions, mode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.revisions.SamePlan(expected, mode) {
		return errPlanChanged
	}
	if s.settings.Mode == mode {
		return nil
	}
	next := cloneSettings(s.settings)
	next.Mode = mode
	return s.commitLocked(next)
}

func (s *SettingsService) AutomationState() (disabled bool, version uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings.DisableExternalControl, s.revisions.Automation
}
