package control

import (
	"errors"
	"testing"

	engineRuntime "github.com/Hypostasis-Cat/HypoMux/engine/internal/runtime"
)

type fakeExemption struct {
	failures int
	calls    int
	cause    error
}

func (f *fakeExemption) Close() error {
	f.calls++
	if f.calls <= f.failures {
		return f.cause
	}
	return nil
}
func (*fakeExemption) FilterIDs() []uint64 { return nil }

func TestExemptionReplacementRetainsFailedRollbackUntilStop(t *testing.T) {
	c := New(nil, Events{})
	active := &fakeExemption{failures: 3, cause: errors.New("retire failed")}
	candidate := &fakeExemption{failures: 1, cause: errors.New("rollback failed")}
	c.exemption.active = active
	_, _ = c.runtime.Transition(engineRuntime.StateStarting, "test")
	_, _ = c.runtime.Transition(engineRuntime.StateRunning, "test")
	err := c.exemption.replace(candidate)
	if !errors.Is(err, active.cause) || !errors.Is(err, candidate.cause) || !errors.Is(err, ErrExemption) {
		t.Fatalf("lost cleanup errors: %v", err)
	}
	for range 2 {
		stopped, err := c.Stop()
		if stopped || !errors.Is(err, active.cause) || c.Idle() || c.Snapshot().State != engineRuntime.StateFailed {
			t.Fatalf("stop abandoned live filter: %+v, %v", c.Snapshot(), err)
		}
	}
	if stopped, err := c.Stop(); !stopped || err != nil || !c.Idle() {
		t.Fatalf("final stop: %v, %v", stopped, err)
	}
	if active.calls != 4 || candidate.calls != 2 {
		t.Fatalf("close calls: active=%d, rollback=%d", active.calls, candidate.calls)
	}
}
