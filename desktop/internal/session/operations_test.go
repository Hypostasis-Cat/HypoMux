package session

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestStopOvertakesStartWithoutOvertakingCleanup(t *testing.T) {
	m := New(nil)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*3)
	defer cancel()
	entered := make(chan struct{})
	release := make(chan struct{})
	stopping := make(chan struct{})
	var calls atomic.Int32
	action := func(ctx context.Context) (any, error) {
		calls.Add(1)
		close(entered)
		<-ctx.Done()
		<-release
		return nil, ctx.Err()
	}
	start, _ := control.NewRequest("network.start", "tun")
	first, err := m.Submit(control.Desktop, start, action)
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	if second, e := m.Submit(control.Desktop, start, action); e != nil || second.ID != first.ID {
		t.Fatal(second, e)
	}
	changed, _ := control.NewRequest("network.start", "proxy")
	changed.ID = start.ID
	if _, e := m.Submit(control.Desktop, changed, action); e == nil {
		t.Fatal("changed parameters reused an operation")
	}
	stop, _ := control.NewRequest("network.stop")
	_, err = m.Submit(control.Launcher, stop, func(context.Context) (any, error) { close(stopping); return "stopped", nil })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopping:
		t.Fatal("stop bypassed unfinished cleanup")
	default:
	}
	close(release)
	finished, e := m.Get(ctx, control.Launcher, stop.ID, true)
	if e != nil || finished.State != "succeeded" || calls.Load() != 1 {
		t.Fatal(finished, e, calls.Load())
	}
	canceled, e := m.Get(ctx, control.Desktop, first.ID, true)
	if e != nil || canceled.State != "canceled" {
		t.Fatal(canceled, e)
	}
	if _, e = m.Get(ctx, control.CLI, stop.ID, true); e == nil {
		t.Fatal("exposed another role's operation")
	}
	if err = m.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
func TestWaiterDisconnectCannotCancelAcceptedCommand(t *testing.T) {
	m := New(nil)
	r, _ := control.NewRequest("network.start", "proxy")
	release := make(chan struct{})
	_, err := m.Submit(control.CLI, r, func(ctx context.Context) (any, error) { <-release; return true, ctx.Err() })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = m.Get(ctx, control.CLI, r.ID, true); err == nil {
		t.Fatal("waiter did not detach")
	}
	close(release)
	op, err := m.Get(context.Background(), control.CLI, r.ID, true)
	if err != nil || op.State != "succeeded" {
		t.Fatal(op, err)
	}
}
