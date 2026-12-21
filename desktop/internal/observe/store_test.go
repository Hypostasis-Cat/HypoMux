package observe

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLateSampleAndReadIsolation(t *testing.T) {
	s := New(EngineSnapshot{})
	s.sample(func() (EngineSnapshot, error) {
		s.Publish(EngineSnapshot{Phase: "stopped"})
		return EngineSnapshot{Phase: "running"}, nil
	})
	if s.Read().Snapshot.Phase != "stopped" {
		t.Fatal("late sample changed stopped state")
	}
	stamp := time.Now()
	for i := 0; i < HistorySize+20; i++ {
		s.Publish(EngineSnapshot{Phase: "running", StartedAt: stamp, SampledAt: stamp.Add(time.Duration(i) * time.Second), DownloadBPS: float64(i)})
	}
	v := s.Read()
	if len(v.History) != HistorySize || v.History[0].Download != 20 {
		t.Fatal(v.History)
	}
	s.sample(func() (EngineSnapshot, error) { return EngineSnapshot{}, errors.New("slow") })
	stale := s.Wait(context.Background(), v.Sequence)
	if !stale.Snapshot.Stale || stale.Snapshot.SampledAt != v.Snapshot.SampledAt || len(stale.History) != HistorySize {
		t.Fatal("missing data reported as zero")
	}
	s.Publish(EngineSnapshot{Phase: "stopped"})
	if len(s.Read().History) != 0 || len(v.History) != HistorySize {
		t.Fatal("invalidated an in-flight view")
	}
}

func TestSchedulingCommitInvalidatesOldSamplesWithoutFabricatingTraffic(t *testing.T) {
	stamp := time.Now()
	s := New(EngineSnapshot{Phase: "stopped", Mode: "proxy", Strategy: "round-robin"})
	s.UpdateScheduling("tun", "weighted", true)
	if got := s.Read().Snapshot; got.Mode != "tun" || got.Strategy != "weighted" || !got.Weighted {
		t.Fatalf("idle choices not published: %+v", got)
	}
	s.Publish(EngineSnapshot{Phase: "running", Mode: "tun", Strategy: "weighted", Weighted: true, SampledAt: stamp, DownloadBPS: 123})
	before := s.Read()
	s.sample(func() (EngineSnapshot, error) {
		s.UpdateScheduling("proxy", "latency-first", false)
		late := before.Snapshot
		late.SampledAt = stamp.Add(time.Second)
		return late, nil
	})
	after := s.Read()
	if after.Sequence != before.Sequence+1 || after.Snapshot.Strategy != "latency-first" || after.Snapshot.Weighted || after.Snapshot.Mode != "tun" {
		t.Fatalf("late sample overwrote scheduling or changed live mode: %+v", after)
	}
	if len(after.History) != 1 || after.History[0].Download != 123 || !after.Snapshot.SampledAt.Equal(stamp) || before.Snapshot.Strategy != "weighted" {
		t.Fatal("metadata change rewrote history")
	}
	s.UpdateScheduling("tun", "latency-first", false)
	if after.Sequence != s.Read().Sequence {
		t.Fatal("unchanged choices woke observers")
	}
}
