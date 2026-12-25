package services

import (
	"context"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// Each telemetry sample acknowledges Core's current exclusion. Only report
// a missing exclusion, for example when a direct download spent the balance.
func pendingQuota(links []config.LocalLink, data map[string]LinkUsage, bindings map[string]string, rows []adapterTelemetry, now time.Time) map[string]string {
	var pending map[string]string
	for _, r := range rows {
		if r.Quota == "month" {
			continue
		}
		id := bindings[r.Name]
		for _, link := range links {
			if link.ID != id {
				continue
			}
			used := data[id]
			used.roll(now)
			period := ""
			if link.Monthly > 0 && used.MonthBytes >= int64(link.Monthly)<<20 {
				period = "month"
			} else if link.Daily > 0 && used.DayBytes >= int64(link.Daily)<<20 && r.Quota != "day" {
				period = "day"
			}
			if period != "" {
				if pending == nil {
					pending = map[string]string{}
				}
				pending[r.Name] = period
			}
		}
	}
	return pending
}

func (s *EngineService) syncQuota(ctx context.Context, bindings map[string]string, t telemetryResult) error {
	if s.settings == nil || t.StartedAt.IsZero() {
		return nil
	}
	links := s.settings.UsageLinks()
	if len(links) == 0 {
		return nil
	}
	now := time.Now()
	s.usage.mu.Lock()
	pending := pendingQuota(links, s.usage.data, bindings, t.Adapters, now)
	s.usage.mu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	var ignored struct{}
	return s.client.Request(ctx, "engine.scheduling", map[string]any{"quota_exhausted": map[string]any{"started_at": t.StartedAt, "date": now.Format("2006-01-02"), "links": pending}}, &ignored)
}
