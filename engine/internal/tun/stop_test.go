package tun

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestStopRetriesOnlyUnfinishedRunCleanup(t *testing.T) {
	s, _, _ := testSupervisor(t, "stable")
	transient := errors.New("synthetic TUN cleanup failure")
	var calls, removed atomic.Int32
	s.cleanup = func(context.Context) error {
		switch calls.Add(1) {
		case 2, 3:
			return transient
		}
		return nil
	}
	s.stageConfig = func(cfg *Config) (string, func(), error) {
		return cfg.ConfigPath, func() { removed.Add(1) }, nil
	}
	cfg := testConfig(t)
	if _, err := s.Activate(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		status, err := s.Stop(context.Background())
		if !errors.Is(err, transient) || status.State != StateFailed || status.LastError == "" {
			t.Fatalf("cleanup %d lost failure: %+v, %v", attempt+1, status, err)
		}
		if _, err := s.Activate(context.Background(), cfg); err == nil {
			_, _ = s.Stop(context.Background())
			t.Fatal("new activation overwrote the unfinished run")
		}
	}
	for range 2 {
		if status, err := s.Stop(context.Background()); err != nil || status.State != StateStopped {
			t.Fatalf("retry failed: %+v, %v", status, err)
		}
	}
	if calls.Load() != 4 || removed.Load() != 1 {
		t.Fatalf("cleanup calls %d, config removals %d", calls.Load(), removed.Load())
	}
}

func TestStopAfterCancellationJoinsCleanupOfSameRun(t *testing.T) {
	s, _, _ := testSupervisor(t, "stable")
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	s.cleanup = func(context.Context) error {
		if calls.Add(1) == 2 {
			close(started)
			<-release
		}
		return nil
	}
	if _, err := s.Activate(context.Background(), testConfig(t)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, first := s.Stop(ctx)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("cleanup did not start")
	}
	_, second := s.Stop(ctx)
	close(release)
	status, err := s.Stop(context.Background())
	if !errors.Is(first, context.Canceled) || !errors.Is(second, context.Canceled) {
		t.Fatalf("stop acknowledged while cleanup was blocked: %v, %v", first, second)
	}
	if err != nil || status.State != StateStopped || calls.Load() != 2 {
		t.Fatalf("stop did not join the previous run: %+v, %v, calls=%d", status, err, calls.Load())
	}
}
