package config

func (s *Store) RememberedWFPCompatibilityFailure() (bool, string) {
	s.mu.RLock()
	state := s.settings.WFPCompatibility
	s.mu.RUnlock()
	if state.Status != "failed" || state.Fingerprint == "" ||
		state.Fingerprint != currentWFPFingerprint() {
		return false, ""
	}
	return true, state.Detail
}

func (s *Store) RememberWFPCompatibilityFailure(detail string) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	next := Clone(s.settings)
	next.WFPCompatibility = WFPCompatibilityState{
		Status:      "failed",
		Fingerprint: currentWFPFingerprint(),
		Detail:      limitSettingText(detail, 1024),
	}
	return s.commitLocked(next)
}

func (s *Store) ClearWFPCompatibilityFailure() error {
	s.writer.Lock()
	defer s.writer.Unlock()
	next := Clone(s.settings)
	next.WFPCompatibility = WFPCompatibilityState{
		Status:      "healthy",
		Fingerprint: currentWFPFingerprint(),
	}
	return s.commitLocked(next)
}

func limitSettingText(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	return value[:limit]
}
