package observe

import "time"

// Share a measurement window across readers. Closely spaced requests must
// not consume the baseline and amplify individual relay buffer writes.
const minimumThroughputInterval = 500 * time.Millisecond

type counters struct {
	valid                  bool
	down, up               int64
	downloadBPS, uploadBPS float64
}

func measure(previous counters, down, up int64, elapsed time.Duration) counters {
	now := counters{down: down, up: up}
	if elapsed > 0 && down >= previous.down && up >= previous.up {
		now.valid = true
		now.downloadBPS = float64(down-previous.down) / elapsed.Seconds()
		now.uploadBPS = float64(up-previous.up) / elapsed.Seconds()
	}
	return now
}

// Throughput is owned by one session. The caller serializes updates and
// supplies stable adapter IDs, so a replaced device starts a new baseline.
type Throughput struct {
	startedAt, at time.Time
	total         counters
	links         map[string]counters
	nic           map[string]nicReading
}

func (s *Throughput) Reset() { *s = Throughput{} }

func (s *Throughput) Update(view *EngineSnapshot, down, up int64) {
	s.record(view, down, up)
	// A later telemetry snapshot may still be using the previous rate window.
	view.RateSampledAt = s.at
	view.RateValid = s.total.valid
	view.DownloadBPS, view.UploadBPS = s.total.downloadBPS, s.total.uploadBPS
	for i := range view.Adapters {
		link := &view.Adapters[i]
		rates := s.links[link.ID]
		link.RateValid = rates.valid
		link.DownloadBPS, link.UploadBPS = rates.downloadBPS, rates.uploadBPS
	}
}

func (s *Throughput) record(view *EngineSnapshot, down, up int64) {
	if view.SampledAt.IsZero() || (!s.at.IsZero() && (view.StartedAt.Before(s.startedAt) ||
		(view.StartedAt.Equal(s.startedAt) && !view.SampledAt.After(s.at)))) {
		return
	}
	elapsed := view.SampledAt.Sub(s.at)
	if s.at.IsZero() || !view.StartedAt.Equal(s.startedAt) || elapsed >= 30*time.Second ||
		down < s.total.down || up < s.total.up {
		elapsed = 0
		s.nic = nil
	} else if elapsed < minimumThroughputInterval {
		return
	}
	links := make(map[string]counters, len(view.Adapters))
	for _, adapter := range view.Adapters {
		previous, known := s.links[adapter.ID]
		interval := elapsed
		if !known {
			interval = 0
		}
		links[adapter.ID] = measure(previous, adapter.BytesDown, adapter.BytesUp, interval)
	}
	s.startedAt, s.at = view.StartedAt, view.SampledAt
	s.total = measure(s.total, down, up, elapsed)
	s.links = links
}
