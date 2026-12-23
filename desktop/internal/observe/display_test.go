package observe

import (
	"testing"
	"time"
)

func TestDisplayUpdateKeepsSamplingWindowAndBackgroundCadence(t *testing.T) {
	s := New(EngineSnapshot{})
	snap := EngineSnapshot{Phase: "running", SampledAt: time.Now(), DownloadBPS: 800}
	s.Publish(snap)
	s.sample(func() (EngineSnapshot, error) {
		before := s.Read()
		changed := s.Changed()
		s.DisplayChanged()
		select {
		case <-changed:
		default:
			t.Fatal("missing change notification")
		}
		after := s.Read()
		if after.Sequence != before.Sequence+1 || len(after.History) != 1 || !s.observedUntil.IsZero() || len(s.wake) != 0 {
			t.Fatal("display change requested more telemetry or added history")
		}
		snap.SampledAt = snap.SampledAt.Add(time.Second)
		snap.DownloadBPS = 1200
		return snap, nil
	})
	if got := s.Read(); len(got.History) != 2 || got.Snapshot.DownloadBPS != 1200 {
		t.Fatal("discarded in-flight sample", got)
	}
}
