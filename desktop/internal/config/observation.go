package config

// Sampling never needs copies of routing rules, subscriptions or adapter lists.
type Observation struct {
	Mode, Strategy                string
	Weighted, BlockedDomainBypass bool
}

func (s *Store) Observation() Observation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Observation{
		Mode: s.settings.Mode, Strategy: EffectiveStrategy(s.settings), Weighted: s.settings.Weighted,
		BlockedDomainBypass: s.settings.BlockedDomainBypass,
	}
}

func (s *Store) Scheduling() (mode, strategy string, weighted bool) {
	current := s.Observation()
	return current.Mode, current.Strategy, current.Weighted
}
