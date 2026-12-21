package hotspot

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestStopCancelsOnlyRegisteredStartAndRejectsStaleRestore(t *testing.T) {
	var lifecycle Lifecycle
	revision := lifecycle.Revision()
	entered := make(chan struct{})
	result := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() {
		result <- lifecycle.Start(ctx, revision, func(active context.Context) error {
			close(entered)
			<-active.Done()
			return active.Err()
		})
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("start did not run")
	}
	unexpected := func(context.Context) error { t.Fatal("duplicate or stale startup executed"); return nil }
	if err := lifecycle.Start(ctx, revision, unexpected); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	first := lifecycle.BeginStop()
	second := lifecycle.BeginStop()
	if err := <-result; !errors.Is(err, ErrCanceled) {
		t.Fatal(err)
	}
	first()
	if err := lifecycle.Start(ctx, lifecycle.Revision(), unexpected); !errors.Is(err, ErrCanceled) {
		t.Fatal("second stop still pending", err)
	}
	second()
	if err := lifecycle.Start(ctx, revision, unexpected); !errors.Is(err, ErrCanceled) {
		t.Fatal("stale restoration", err)
	}
	if err := lifecycle.Start(ctx, lifecycle.Revision(), func(context.Context) error { return nil }); err != nil {
		t.Fatal("fresh start", err)
	}
}
