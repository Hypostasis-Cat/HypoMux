// Package hotspot tracks user intent across manual starts and automatic
// recovery. The caller owns the TUN lifecycle and the Windows worker.
package hotspot

import (
	"context"
	"errors"
	"sync"
)

var (
	ErrCanceled = errors.New("已取消开启热点")
	ErrBusy     = errors.New("热点正在启动，请等待完成或先停止热点")
)

// Lifecycle serializes startup reservations before they wait on the TUN gate.
// A stop revokes both the active reservation and older restoration attempts.
type Lifecycle struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	stops    int
	revision uint64
}

func (l *Lifecycle) Revision() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.revision
}

func (l *Lifecycle) Starting() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cancel != nil
}

func (l *Lifecycle) Start(parent context.Context, revision uint64, run func(context.Context) error) error {
	l.mu.Lock()
	if l.stops > 0 || l.revision != revision {
		l.mu.Unlock()
		return ErrCanceled
	}
	if l.cancel != nil {
		l.mu.Unlock()
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(parent)
	l.cancel = cancel
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.cancel = nil
		l.mu.Unlock()
		cancel()
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	err := run(ctx)
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return ErrCanceled
	}
	return err
}

// BeginStop must precede waiting for the TUN gate. Defer the returned
// function until shutdown has released it, even on timeout.
func (l *Lifecycle) BeginStop() func() {
	l.mu.Lock()
	l.revision++
	l.stops++
	cancel := l.cancel
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return func() {
		l.mu.Lock()
		l.stops--
		l.mu.Unlock()
	}
}
