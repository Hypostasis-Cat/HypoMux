package observe

import "time"

// NICCounters is a single OS interface, keyed by stable adapter ID. A zero
// LUID means the selected interface could not be read in this sample.
type NICCounters struct {
	LUID, Received, Sent uint64
	// A change in counter family needs a new baseline, even on the same device.
	SplitReceived, SplitSent bool
}

type nicReading struct {
	NICCounters
	at   time.Time
	rate *Rate
}

func (prev nicReading) next(at time.Time, c NICCounters) nicReading {
	next := nicReading{NICCounters: c, at: at}
	elapsed := at.Sub(prev.at)
	if c.LUID == 0 || prev.LUID != c.LUID || elapsed >= 30*time.Second ||
		c.SplitReceived != prev.SplitReceived || c.SplitSent != prev.SplitSent ||
		c.Received < prev.Received || c.Sent < prev.Sent {
		return next
	}
	if elapsed < minimumThroughputInterval {
		return prev
	}
	next.rate = &Rate{
		Download: float64(c.Received-prev.Received) / elapsed.Seconds(),
		Upload:   float64(c.Sent-prev.Sent) / elapsed.Seconds(),
	}
	return next
}

// UpdateNIC follows Update in the Agent sampler. Use the time of the local
// counter read, independent of any delay in receiving the Core's response.
func (s *Throughput) UpdateNIC(at time.Time, selected map[string]NICCounters) *NICRates {
	if len(selected) == 0 {
		s.nic = nil
		return nil
	}
	next := make(map[string]nicReading, len(selected))
	rates := &NICRates{Links: make(map[string]Rate, len(selected))}
	var total Rate
	for id, counters := range selected {
		reading := s.nic[id].next(at, counters)
		next[id] = reading
		if reading.rate != nil {
			rates.Links[id] = *reading.rate
			total.Download += reading.rate.Download
			total.Upload += reading.rate.Upload
		}
	}
	s.nic = next
	if len(rates.Links) == len(selected) {
		rates.Total = &total
	}
	return rates
}
