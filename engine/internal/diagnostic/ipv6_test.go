package diagnostic

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type scriptedIPv6 struct {
	t      *testing.T
	steps  []probeResult
	closed int
}

func (s *scriptedIPv6) ProbeIPv6(src, dst [16]byte, index uint32, payload []byte, timeout time.Duration) probeResult {
	if src != [16]byte{15: 1} || dst != [16]byte{15: 1} || index != 7 || len(payload) == 0 || timeout <= 0 || timeout > time.Second {
		s.t.Fatal("incorrect IPv6 request")
	}
	step := s.steps[0]
	s.steps = s.steps[1:]
	return step
}
func (s *scriptedIPv6) Close() { s.closed++ }

func TestIPv6NativeOutcomes(t *testing.T) {
	ok := probeResult{success: true, roundTripTimeMS: 4}
	timeout := probeResult{errorCode: 11010}
	failure := probeResult{errorCode: 11050}
	for _, tc := range []struct {
		name           string
		steps          []probeResult
		status, note   string
		loss, received int
	}{
		{"loopback", []probeResult{ok, ok}, "available", "", 0, 2},
		{"send", []probeResult{failure, timeout}, "unavailable", "11050", -1, 0},
		{"mixed", []probeResult{failure, ok}, "unavailable", "11050", -1, 1},
		{"timeout", []probeResult{timeout}, "unavailable", "11010", 100, 0},
		{"reply", []probeResult{{replyStatus: 11003}}, "unavailable", "reply status: 11003", 100, 0},
		{"binding", []probeResult{{bindError: true, errorCode: 1231}, timeout}, "unavailable", "bind failed (WinError 1231)", -1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &scriptedIPv6{t: t, steps: tc.steps}
			got := runIPv6WithProber(t.Context(), Config{IfIndex: 7, Count: len(tc.steps), Timeout: time.Second}, Result{SourceIP: "::1", TargetIP: "::1"}, func() (ipv6Prober, error) { return probe, nil })
			if got.Sent != len(tc.steps) || got.Received != tc.received || probe.closed != 1 || got.LossRate != tc.loss || got.Status != tc.status || !strings.Contains(got.Note, tc.note) || (tc.note == "" && got.Note != "") {
				t.Fatalf("result=%+v closes=%d", got, probe.closed)
			}
		})
	}
}

func TestIPv6CancelAndOpenFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	base := Result{SourceIP: "::1", TargetIP: "::1", Status: "unavailable"}
	opens := 0
	open := func() (ipv6Prober, error) { opens++; return nil, errors.New("no handle") }
	if got := runIPv6WithProber(ctx, Config{}, base, open); opens != 0 || got.Note != "cancelled" || got.Sent != 0 {
		t.Fatalf("cancelled=%+v opens=%d", got, opens)
	}
	if got := runIPv6WithProber(t.Context(), Config{}, base, open); opens != 1 || got.LossRate != -1 || !strings.Contains(got.Note, "no handle") || got.Sent != 0 {
		t.Fatalf("open failure=%+v opens=%d", got, opens)
	}
}
