package observe

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestHistoryAfterPreservesExactlyTheSharedWindow(t *testing.T) {
	stamp := time.Unix(1700000000, 0)
	s := New(EngineSnapshot{Phase: "stopped"})
	point := EngineSnapshot{Phase: "running", StartedAt: stamp}
	publish := func() {
		point.SampledAt = stamp.Add(time.Duration(point.SessionBytes+1) * time.Second)
		point.SessionBytes++
		point.DownloadBPS = float64(point.SessionBytes)
		s.Publish(point)
	}
	for range HistorySize {
		publish()
	}
	before := s.Read()
	s.Refresh()
	s.UpdateScheduling("proxy", "weighted", true)
	unchanged := s.Read().HistoryAfter(before.Sequence)
	if unchanged.HistoryKeep != HistorySize || len(unchanged.History) != 0 {
		t.Fatal("metadata-only updates should reuse the entire window")
	}
	publish()
	publish()
	after := s.Read()
	got := after.HistoryAfter(before.Sequence)
	if got.HistoryKeep != HistorySize-2 || len(got.History) != 2 ||
		got.History[0].Download != HistorySize+1 || got.History[1].Download != HistorySize+2 {
		t.Fatal("missed or repeated samples", got)
	}
	if len(after.History) != HistorySize || before.History[0].Download != 1 || after.History[0].Download != 3 {
		t.Fatal("a reader changed the shared history")
	}
	for range HistorySize {
		publish()
	}
	for _, seq := range []uint64{0, before.Sequence, s.Read().Sequence + 1} {
		full := s.Read().HistoryAfter(seq)
		if full.HistoryKeep != 0 || len(full.History) != HistorySize {
			t.Fatalf("expected a full window for cursor %d", seq)
		}
	}
	// Even identical timestamps must not splice together two counter epochs.
	before = s.Read()
	point.SessionBytes = 0
	publish()
	reset := s.Read().HistoryAfter(before.Sequence)
	if reset.HistoryKeep != 0 || len(reset.History) != 1 || reset.History[0].Download != 1 {
		t.Fatal("reused samples after counter rollback", reset)
	}
	s.Publish(EngineSnapshot{Phase: "stopped"})
	if stopped := s.Read().HistoryAfter(reset.Sequence); stopped.HistoryKeep != 0 || len(stopped.History) != 0 {
		t.Fatal("stop must clear client history", stopped)
	}
}

func BenchmarkViewEncoding(b *testing.B) {
	start := time.Unix(1700000000, 0).UTC()
	s := New(EngineSnapshot{})
	for i := range HistorySize + 1 {
		s.Publish(EngineSnapshot{
			Phase: "running", Mode: "proxy", StartedAt: start, SampledAt: start.Add(time.Duration(i) * time.Second),
			DownloadBPS: 3100000, UploadBPS: 41000, SessionBytes: int64(i) * 3141000,
			Adapters: []AdapterRuntime{{ID: "Ethernet", DownloadBPS: 2100000}, {ID: "WLAN", DownloadBPS: 1000000}},
			NIC: &NICRates{Total: &Rate{3200000, 42000}, Links: map[string]Rate{
				"Ethernet": {2150000, 32000}, "WLAN": {1050000, 10000},
			}},
		})
	}
	v := s.Read()
	for _, full := range []bool{true, false} {
		name := "Incremental"
		if full {
			name = "Full"
		}
		b.Run(name, func(b *testing.B) {
			var size int
			b.ReportAllocs()
			for b.Loop() {
				view := v
				if !full {
					view = v.HistoryAfter(v.Sequence - 1)
				}
				buf, err := json.Marshal(view)
				if err != nil {
					b.Fatal(err)
				}
				size = len(buf)
			}
			b.ReportMetric(float64(size), "wire-B/op")
		})
	}
}

func TestSamplerTracksDemandWithoutMultiplyingReaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := New(EngineSnapshot{Phase: "stopped"})
		var samples atomic.Int32
		go s.Run(ctx, func() (EngineSnapshot, error) {
			samples.Add(1)
			return EngineSnapshot{Phase: "running", SampledAt: time.Now()}, nil
		})
		check := func(want int32) {
			t.Helper()
			synctest.Wait()
			if got := samples.Load(); got != want {
				t.Fatalf("samples=%d want %d", got, want)
			}
		}
		check(1)
		s.Read() // native tray reads should not enable foreground sampling
		time.Sleep(time.Second)
		check(1)
		time.Sleep(time.Second)
		check(2)
		for i := 1; i <= 3; i++ {
			for range 12 {
				s.Wait(ctx, 0)
			}
			time.Sleep(time.Second)
			check(2 + int32(i))
		}
		time.Sleep(time.Second)
		check(5) // no fast ticks after the last subscription expires
		time.Sleep(time.Second)
		check(6)
		history := s.Read().History
		if len(history) != 6 || history[5].At.Sub(history[4].At) != 2*time.Second {
			t.Fatal("lost background timeline continuity", history)
		}
		s.Refresh()
		check(7) // lifecycle commits take priority over quiet periods
	})
}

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
