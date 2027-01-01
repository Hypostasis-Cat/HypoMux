package proxy

import (
	"testing"
	"time"
)

func TestBusyLinkRechecksAreBounded(t *testing.T) {
	now := time.Now()
	a := Adapter{Name: "a", SourceIP: "127.0.0.1"}
	h := newHealthTable([]Adapter{a})
	h.now = func() time.Time { return now }
	h.recordFamily(a, "tcp4", true)
	for range 6 {
		compareTestTimeout(h, a, "x", now.Add(-time.Second), tcpReceiving)
	}
	if len(testTCPPath(h, a).rounds) != 0 {
		t.Fatal("late result overrode newer success")
	}
	for _, target := range []string{"x", "y", "x", "y"} {
		compareTestTimeout(h, a, target, now, tcpReceiving)
		now = now.Add(time.Second)
	}
	if testTCPPath(h, a).level > 0 {
		t.Fatal("did not allow bounded rechecks while receiving payload")
	}
	compareTestTimeout(h, a, "x", now, tcpReceiving)
	if testTCPPath(h, a).level != 1 {
		t.Fatal("busy payload masked repeated connect failures")
	}
}
