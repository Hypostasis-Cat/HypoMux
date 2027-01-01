package proxy

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestLocalLiveLimitUpdate(t *testing.T) {
	srv, err := New(Config{Adapters: []Adapter{{Name: "A", SourceIP: "127.0.0.1"}}, Local: LocalPolicy{Limits: map[string]AppLimit{"app-0": {Download: 1}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer stopServer(t, srv)
	for _, bad := range []SchedulingConfig{
		{Limits: map[string]AppLimit{"app-0": {Upload: 1}, "unknown": {Download: 1}}},
		{Limits: map[string]AppLimit{"app-0": {Download: -1}}},
		{Limits: map[string]AppLimit{"app-0": {}}, Strategy: StrategyElastic},
		{Limits: map[string]AppLimit{"app-0": {Upload: 10}}, Suspended: true},
	} {
		if _, err := srv.UpdateLimits(bad); err == nil {
			t.Fatal("accepted invalid update")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	p := &srv.limits["app-0"].down
	go func() {
		_, e := (pacedWriter{ctx, p, io.Discard}).Write(make([]byte, 2048))
		done <- e
	}()
	deadline := time.Now().Add(time.Second)
	for {
		p.mu.Lock()
		waiting := p.changed != nil
		p.mu.Unlock()
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no queued data")
		}
		time.Sleep(time.Millisecond)
	}
	old, err := srv.UpdateLimits(SchedulingConfig{Limits: map[string]AppLimit{"app-0": {Upload: 10}}})
	if err != nil || old.Limits["app-0"] != (AppLimit{Download: 1}) {
		t.Fatal(old, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("previous wait was not invalidated")
	}
	rollback, err := srv.UpdateLimits(old)
	if err != nil || rollback.Limits["app-0"] != (AppLimit{Upload: 10}) {
		t.Fatal(rollback, err)
	}
}
