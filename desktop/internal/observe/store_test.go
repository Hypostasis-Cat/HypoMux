package observe

import (
	"context"
	"errors"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
	"testing"
	"time"
)

func TestLateSampleAndReadIsolation(t *testing.T) {
	s := New(services.EngineSnapshot{})
	s.sample(func() (services.EngineSnapshot, error) {
		s.Publish(services.EngineSnapshot{Phase: "stopped"})
		return services.EngineSnapshot{Phase: "running"}, nil
	})
	if s.Read().Snapshot.Phase != "stopped" {
		t.Fatal("late sample changed stopped state")
	}
	stamp := time.Now()
	for i := 0; i < HistorySize+20; i++ {
		s.Publish(services.EngineSnapshot{Phase: "running", StartedAt: stamp, SampledAt: stamp.Add(time.Duration(i) * time.Second), DownloadBPS: float64(i)})
	}
	v := s.Read()
	if len(v.History) != HistorySize || v.History[0].Download != 20 {
		t.Fatal(v.History)
	}
	s.sample(func() (services.EngineSnapshot, error) { return services.EngineSnapshot{}, errors.New("slow") })
	stale := s.Wait(context.Background(), v.Sequence)
	if !stale.Snapshot.Stale || stale.Snapshot.SampledAt != v.Snapshot.SampledAt || len(stale.History) != HistorySize {
		t.Fatal("missing data reported as zero")
	}
	s.Publish(services.EngineSnapshot{Phase: "stopped"})
	if len(s.Read().History) != 0 || len(v.History) != HistorySize {
		t.Fatal("invalidated an in-flight view")
	}
}
