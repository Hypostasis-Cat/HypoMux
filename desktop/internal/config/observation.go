package config

// Periodic tray, telemetry and isolation checks never need copies of routing
// rules, subscriptions or adapter lists. Keep this projection scalar only.
type Observation struct {
	Mode, Strategy, Language                       string
	Weighted, SystemProxyTakeover, SteamCDNEnabled bool
	BlockedDomainBypass, BlockedDomainExpiry       bool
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
		Mode: s.settings.Mode, Strategy: EffectiveStrategy(s.settings), Weighted: s.settings.Weighted,
		Language: s.settings.Language, SystemProxyTakeover: s.settings.SystemProxyTakeover,
		SteamCDNEnabled:     s.settings.SteamCDNEnabled,
		BlockedDomainBypass: s.settings.BlockedDomainBypass, BlockedDomainExpiry: s.settings.BlockedDomainExpiry,
	}, s.revisions
}

func (s *Store) Scheduling() (mode, strategy string, weighted bool) {
	current := s.Observation()
	return current.Mode, current.Strategy, current.Weighted
}
