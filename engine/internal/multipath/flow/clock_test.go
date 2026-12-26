package flow

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestGraceClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := bridge{workers: workers{ctx: t.Context()}, offline: time.Now()}
		if err := b.opts.defaults(); err != nil {
			t.Fatal(err)
		}
		if err := b.run(nil); !errors.Is(err, errPathsLost) {
			t.Fatal(err)
		}
		if d := time.Since(b.offline); d != 8*time.Second {
			t.Fatalf("last path grace = %v", d)
		}
	})
}

func TestNodeLimitClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := NewLimit(1000)
		if l == nil {
			t.Fatal("missing rate")
		}
		start := time.Now()
		var wg sync.WaitGroup
		completions := make(chan time.Duration, 2)
		for range 2 {
			wg.Go(func() {
				if l.wait(t.Context(), 125000) {
					completions <- time.Since(start)
				}
			})
		}
		wg.Wait()
		if len(completions) != 2 || <-completions != time.Second || <-completions != 2*time.Second {
			t.Fatal("flows did not share the budget")
		}
		time.Sleep(20 * time.Second)
		then := time.Now()
		if !l.wait(t.Context(), 125000) || time.Since(then) != time.Second {
			t.Fatal("banked idle capacity")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if l.wait(ctx, 125000) {
			t.Fatal("ignored cancellation")
		}
	})
}
