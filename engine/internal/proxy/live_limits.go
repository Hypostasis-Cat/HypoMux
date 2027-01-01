package proxy

import "errors"

// A rate-only scheduling command updates just the previously provisioned
// classes. Missing classes cannot create an unclassified socket on the fly.
func (s *Server) UpdateLimits(next SchedulingConfig) (SchedulingConfig, error) {
	if next.Exhausted != nil || len(next.Limits) == 0 || next.Suspended || next.Strategy != "" || next.Weighted || len(next.Adapters) != 0 {
		return SchedulingConfig{}, errors.New("rate updates cannot change adapters")
	}
	if err := (LocalPolicy{Limits: next.Limits}).validate(); err != nil {
		return SchedulingConfig{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return SchedulingConfig{}, errors.New("engine is not running")
	}
	for name := range next.Limits {
		if s.limits[name] == nil {
			return SchedulingConfig{}, errors.New("class was not provisioned at start")
		}
	}
	previous := SchedulingConfig{Limits: map[string]AppLimit{}}
	for name, limit := range next.Limits {
		p := s.limits[name]
		previous.Limits[name] = AppLimit{Download: p.down.set(limit.Download*1024) / 1024, Upload: p.up.set(limit.Upload*1024) / 1024}
	}
	return previous, nil
}
