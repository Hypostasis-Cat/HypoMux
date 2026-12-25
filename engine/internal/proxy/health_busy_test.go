package proxy

import (
	"testing"
	"time"
)

func TestBusyLinkRechecksAreBounded(t *testing.T) {
	now := time.Now()
	h := newHealthTable([]Adapter{{Name: "a"}})
	h.now = func() time.Time { return now }
	h.recordSuccess("a", "")
	for range 6 {
		h.recordTimeoutSince("a", "x", now.Add(-time.Second), tcpReceiving)
	}
	if h.adapters["a"].timeoutFailures != 0 {
		t.Fatal("late result overrode newer success")
	}
	for _, target := range []string{"x", "y", "x", "y"} {
		h.recordTimeoutSince("a", target, now, tcpReceiving)
	}
	if h.adapters["a"].consecutiveFailures > 0 {
		t.Fatal("did not allow bounded rechecks while receiving payload")
	}
	h.recordTimeoutSince("a", "x", now, tcpReceiving)
	if h.adapters["a"].consecutiveFailures != 1 {
		t.Fatal("busy payload masked repeated connect failures")
	}
}
