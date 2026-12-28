package config

// The running session can differ from the next launch mode. An unset
// preference lets older desktop profiles migrate their local choice once.
func (s *Store) RateSource(mode string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	switch mode {
	case "proxy":
		return s.settings.ProxyRateSource
	case "tun":
		return s.settings.TUNRateSource
	}
	return ""
}

// Periodic tray, telemetry and isolation checks never need copies of routing
// rules, subscriptions or adapter lists. Keep this projection scalar only.
type Observation struct {
	CLIRestrictions
	Mode, Strategy, Language                       string
	Weighted, SystemProxyTakeover, SteamCDNEnabled bool
	BlockedDomainBypass, BlockedDomainExpiry       bool
	DisableExternalControl                         bool
	StrictRoute                                    bool
}

func (s *Store) Observation() Observation {
	current, _ := s.ObserveWithRevisions()
	return current
}

// Capture the exact revision whose mode and takeover scope are shown by
// an approval dialog, without cloning the full routing table.
func (s *Store) ObserveWithRevisions() (Observation, Revisions) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Observation{
		CLIRestrictions: s.settings.CLIRestrictions,
		Mode:            s.settings.Mode, Strategy: EffectiveStrategy(s.settings), Weighted: s.settings.Weighted,
		Language: s.settings.Language, SystemProxyTakeover: s.settings.SystemProxyTakeover,
		SteamCDNEnabled:        s.settings.SteamCDNEnabled,
		DisableExternalControl: s.settings.DisableExternalControl,
		StrictRoute:            s.settings.StrictRoute,
		BlockedDomainBypass:    s.settings.BlockedDomainBypass, BlockedDomainExpiry: s.settings.BlockedDomainExpiry,
	}, s.revisions
}

func (s *Store) Scheduling() (mode, strategy string, weighted bool) {
	current := s.Observation()
	return current.Mode, current.Strategy, current.Weighted
}
