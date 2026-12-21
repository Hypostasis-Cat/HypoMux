package proxy

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestStopWaitsForPreviousDrainBeforeRestart(t *testing.T) {
	s, err := New(Config{Adapters: []Adapter{{Name: "test", SourceIP: "127.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Start(); err != nil {
		t.Fatal(err)
	}
	// Keep one worker alive deterministically, even after cancellation.
	s.wg.Add(1)
	blocked := true
	defer func() {
		if blocked {
			s.wg.Done()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.Stop(ctx)
	}()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for attempt := range 2 {
		if err := s.Stop(canceled); !errors.Is(err, context.Canceled) {
			t.Fatalf("stop %d acknowledged before the previous workers exited: %v", attempt+1, err)
		}
	}
	if _, err := s.Start(); err == nil {
		t.Fatal("reused a server with unfinished workers")
	}
	s.wg.Done()
	blocked = false
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatalf("wait for drain: %v", err)
	}
	if _, err := s.Start(); err != nil {
		t.Fatalf("start after drain: %v", err)
	}
}

type retryCloseListener struct {
	net.Listener
	err   error
	calls int
}

func (l *retryCloseListener) Close() error {
	l.calls++
	if l.calls == 1 {
		return l.err
	}
	return l.Listener.Close()
}

func TestStopRetriesOnlyFailedListeners(t *testing.T) {
	s, err := New(Config{Adapters: []Adapter{{Name: "test", SourceIP: "127.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.New("synthetic listener close failure")
	var listener *retryCloseListener
	s.listenTCP = func(network, address string) (net.Listener, error) {
		l, err := net.Listen(network, address)
		if err != nil || listener != nil {
			return l, err
		}
		listener = &retryCloseListener{Listener: l, err: cause}
		return listener, nil
	}
	if _, err := s.Start(); err != nil {
		t.Fatal(err)
	}
	defer listener.Listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Stop(ctx); !errors.Is(err, cause) {
		t.Fatalf("stop lost listener failure: %v", err)
	}
	if _, err := s.Start(); err == nil {
		t.Fatal("started with a pending listener")
	}
	for range 2 {
		if err := s.Stop(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if listener.calls != 2 {
		t.Fatalf("close calls = %d", listener.calls)
	}
}
