package config

import (
	"errors"
	"maps"
	"slices"
)

const (
	profileFormat  = "hypomux-profile"
	profileVersion = 1
)

// The value and its revision vector share an atomic on-disk publication.
// Revisions never come from desktop request fields, even on a full migration.
type profileFile struct {
	Profile
	Format                string          `json:"profile_format"`
	Version               int             `json:"profile_version"`
	Revisions             Revisions       `json:"revisions"`
	Rollback              *legacyRollback `json:"legacy_rollback,omitempty"`
	CloseBehaviorMigrated bool            `json:"close_behavior_migrated"`
}

type Revisions struct {
	Network       uint64 `json:"network"`
	Scheduling    uint64 `json:"scheduling"`
	DNS           uint64 `json:"dns"`
	Routing       uint64 `json:"routing"`
	Updates       uint64 `json:"updates"`
	Preferences   uint64 `json:"preferences"`
	Automation    uint64 `json:"automation"`
	Compatibility uint64 `json:"compatibility"`
}

func adapterDNSEqual(a, b []AdapterDNSConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index].AdapterID != b[index].AdapterID ||
			!slices.Equal(a[index].Domains, b[index].Domains) ||
			!slices.Equal(a[index].Servers, b[index].Servers) {
			return false
		}
	}
	return true
}

func (r Revisions) advance(a, b Profile) Revisions {
	if a.Mode != b.Mode || a.SOCKSPort != b.SOCKSPort || a.HTTPPort != b.HTTPPort ||
		a.SystemProxyTakeover != b.SystemProxyTakeover || a.StrictRoute != b.StrictRoute ||
		a.TUNStack != b.TUNStack || a.ForceTUNBypass != b.ForceTUNBypass ||
		a.SteamCDNEnabled != b.SteamCDNEnabled || a.BlockedDomainBypass != b.BlockedDomainBypass ||
		a.BlockedDomainExpiry != b.BlockedDomainExpiry {
		r.Network++
	}
	if EffectiveStrategy(a) != EffectiveStrategy(b) || a.Weighted != b.Weighted ||
		!slices.Equal(a.AllowedAdapterIDs, b.AllowedAdapterIDs) || !slices.Equal(a.SelectedAdapterIDs, b.SelectedAdapterIDs) ||
		!maps.Equal(a.AdapterWeights, b.AdapterWeights) {
		r.Scheduling++
	}
	if a.DNSPolicy != b.DNSPolicy || a.DNSEgressMode != b.DNSEgressMode || a.DNSAdapterID != b.DNSAdapterID ||
		a.DNSServer != b.DNSServer || !slices.Equal(a.DNSServers, b.DNSServers) ||
		!slices.Equal(a.DoHServers, b.DoHServers) || !slices.Equal(a.DoTServers, b.DoTServers) ||
		!adapterDNSEqual(a.AdapterDNS, b.AdapterDNS) {
		r.DNS++
	}
	if a.DefaultOutbound != b.DefaultOutbound || !slices.Equal(a.RoutingMatchOrder, b.RoutingMatchOrder) ||
		!slices.Equal(a.RoutingRules, b.RoutingRules) || !slices.Equal(a.RuleSets, b.RuleSets) {
		r.Routing++
	}
	if a.UpdateChannel != b.UpdateChannel {
		r.Updates++
	}
	if a.CloseToTray != b.CloseToTray || a.Language != b.Language ||
		a.ProxyRateSource != b.ProxyRateSource || a.TUNRateSource != b.TUNRateSource ||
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

func (s *Store) Read() (Profile, Revisions) {
	s.mu.RLock()
	current, version := s.settings, s.revisions
	s.mu.RUnlock()
	return Clone(current), version
}

func (s *Store) Revisions() Revisions {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revisions
}

// Proxy sessions don't compile TUN routing rules. Preference-only edits never
// invalidate a network transaction. Compare revisions to detect A → B → A.
func (r Revisions) SamePlan(other Revisions, mode string) bool {
	return r.Network == other.Network && r.Scheduling == other.Scheduling && r.DNS == other.DNS &&
		(mode != "tun" || (r.Routing == other.Routing && r.Compatibility == other.Compatibility))
}

var ErrPlanChanged = errors.New("启动期间网络配置已更改，请按最新设置重新启动")

// CommitStart commits a new mode only once startup has succeeded. Other domains are merged
// from the current record under the same lock that validates the read set.
func (s *Store) CommitStart(expected Revisions, mode string) error {
	return s.commitStart(expected, mode, false)
}

// An external operation can lose its authorization while waiting for a
// concurrent settings commit. Recheck it at the same point as the plan.
func (s *Store) CommitApprovedStart(expected Revisions, mode string) error {
	return s.commitStart(expected, mode, true)
}

func (s *Store) commitStart(expected Revisions, mode string, external bool) error {
	if mode != "proxy" && mode != "tun" {
		return errors.New("无效的启动模式")
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	if !s.revisions.SamePlan(expected, mode) || (external &&
		(s.settings.DisableExternalControl || expected.Automation != s.revisions.Automation || s.settings.Mode != mode)) {
		return ErrPlanChanged
	}
	if s.settings.Mode == mode {
		return nil
	}
	next := Clone(s.settings)
	next.Mode = mode
	return s.commitLocked(next)
}

func (s *Store) AutomationState() (disabled bool, version uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings.DisableExternalControl, s.revisions.Automation
}

func (s *Store) UpdateChannel() (string, uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings.UpdateChannel, s.revisions.Updates
}
