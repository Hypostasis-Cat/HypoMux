package proxy

import (
	"errors"
	"time"
)

// The Agent also meters its direct range requests. A notice can only close
// admission for a configured period. Never add an Agent total to Core bytes.
type UsageNotice struct {
	StartedAt time.Time         `json:"started_at"`
	Date      string            `json:"date"`
	Links     map[string]string `json:"links"`
}

func (s *Server) NoteExhaustion(update SchedulingConfig) error {
	req := update.Exhausted
	if req == nil || len(req.Links) == 0 || len(req.Links) > 64 || update.Limits != nil || update.Suspended || update.Strategy != "" || len(update.Adapters) > 0 || update.Weighted {
		return errors.New("invalid usage notice")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if !s.running || !s.StartedAt().Equal(req.StartedAt) || req.Date != now.Format("2006-01-02") {
		return errors.New("expired usage notice")
	}
	for name, period := range req.Links {
		l := s.scheduler.links[name]
		if l == nil || !(period == "day" && l.rule.Daily > 0 || period == "month" && l.rule.Monthly > 0) {
			return errors.New("unknown link or unconfigured quota")
		}
	}
	for name, period := range req.Links {
		l := s.scheduler.links[name]
		l.mu.Lock()
		l.accountLocked(now)
		if period == "month" {
			l.rule.MonthBytes = max(l.rule.MonthBytes, l.rule.Monthly<<20)
		} else {
			l.rule.DayBytes = max(l.rule.DayBytes, l.rule.Daily<<20)
		}
		l.mu.Unlock()
	}
	return nil
}
