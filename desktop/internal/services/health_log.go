package services

import (
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

type pathChange struct {
	Sequence   uint64    `json:"sequence"`
	At         time.Time `json:"at"`
	Adapter    string    `json:"adapter"`
	Family     string    `json:"family"`
	Transport  string    `json:"transport"`
	DurationMS int64     `json:"duration_ms"`
	observe.TCPPathStatus
}

type healthCursor struct {
	started  time.Time
	sequence uint64
}

// Called under EngineService.mu. Correlate changes with the sample's
// adapter order without logging raw binding names, addresses or targets.
func (c *healthCursor) collect(t telemetryResult, links []AdapterRuntime) []map[string]any {
	if !c.started.Equal(t.StartedAt) {
		*c = healthCursor{started: t.StartedAt}
	}
	var events []map[string]any
	for _, v := range t.HealthChanges {
		if v.Sequence <= c.sequence {
			continue
		}
		entry := map[string]any{
			"sequence": v.Sequence, "at": v.At, "family": v.Family, "transport": v.Transport,
			"phase": v.Phase, "reason": v.Reason, "rounds": v.Rounds, "failures": v.Failures,
			"target_groups": v.TargetGroups, "duration_ms": v.DurationMS, "sampled_at": t.SampledAt,
		}
		if v.RetryAt != nil {
			entry["retry_at"] = v.RetryAt
		}
		if v.Sequence > c.sequence+1 {
			entry["missed_changes"] = v.Sequence - c.sequence - 1
		}
		c.sequence = v.Sequence
		for i, a := range t.Adapters {
			if a.Name == v.Adapter && i < len(links) {
				entry["link_number"] = i + 1
				entry["connections"] = links[i].Connections
				if links[i].RateValid {
					entry["download_bps"] = links[i].DownloadBPS
					entry["upload_bps"] = links[i].UploadBPS
				}
				break
			}
		}
		events = append(events, entry)
	}
	return events
}
