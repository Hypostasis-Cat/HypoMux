package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func watchSample(sequence uint64) statusData {
	valid := true
	return statusData{Phase: "running", Mode: "proxy", Strategy: "weighted", SampledAt: time.Now(), Sequence: sequence, SessionBytes: 19000000000000001, SampleValid: &valid}
}

func TestTrafficReconnectPreservesOfflineError(t *testing.T) {
	app := testApplication("agent", func(control.Request) (any, *control.Error) {
		return watchSample(1), nil
	})
	dial := app.Client.Dial
	sent := false
	app.Client.Dial = func(ctx context.Context) (net.Conn, error) {
		if sent {
			return nil, agentclient.ErrAgentAbsent
		}
		sent = true
		return dial(ctx)
	}
	connects := 0
	b := backend{connect: func(ctx context.Context) (agentclient.Application, control.Hello, error) {
		connects++
		if connects == 1 {
			return testBackend(app, "status").connect(ctx)
		}
		return agentclient.Application{}, control.Hello{}, agentclient.ErrAgentAbsent
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var out, logs bytes.Buffer
	code := watchTraffic(ctx, b, options{json: true, timeout: 450 * time.Millisecond}, &out, &logs)
	if code != 3 || connects < 3 || logs.Len() != 0 || !strings.Contains(out.String(), `"sequence":"1"`) ||
		!strings.Contains(out.String(), `"code":"offline"`) {
		t.Fatal(code, connects, out.String(), logs.String())
	}
}

type sampleOutput struct {
	bytes.Buffer
	remaining int
	cancel    func()
}

func (w *sampleOutput) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	w.remaining--
	if w.remaining == 0 {
		w.cancel()
	}
	return n, err
}

func TestTrafficStreamSkipsDuplicateSnapshotsAndReportsGaps(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var out, logs bytes.Buffer
	samples := []uint64{1, 1, 15}
	var calls atomic.Int32
	app := testApplication("agent", func(req control.Request) (any, *control.Error) {
		index := int(calls.Add(1)) - 1
		expected := []string{"0", "1", "1"}
		if index >= len(samples) || req.Method != "status.wait" || len(req.Params) != 1 || string(req.Params[0]) != expected[index] {
			t.Errorf("invalid watch request %+v", req)
			return nil, control.Failure("invalid", "invalid request")
		}
		return watchSample(samples[index]), nil
	})
	code := runWithBackend(ctx, []string{"traffic", "watch", "--count=2", "--json"}, &out, &logs, testBackend(app, "status", "status.wait"))
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if code != 0 || calls.Load() != 3 || ctx.Err() != nil || logs.Len() != 0 || len(lines) != 2 || !strings.Contains(lines[1], `"sequence":"15"`) ||
		!strings.Contains(lines[1], `"skippedSequences":"13"`) {
		t.Fatal(code, out.String(), logs.String())
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) || !strings.Contains(line, `"session_bytes":"19000000000000001"`) {
			t.Fatal(line)
		}
	}
}

func TestTrafficDurationBoundsAnIdleStream(t *testing.T) {
	var calls atomic.Int32
	app := testApplication("agent", func(control.Request) (any, *control.Error) {
		calls.Add(1)
		return watchSample(1), nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var out, logs bytes.Buffer
	code := runWithBackend(ctx, []string{"traffic", "watch", "--count=2", "--duration=500ms", "--json"}, &out, &logs, testBackend(app, "status"))
	if code != 0 || ctx.Err() != nil || calls.Load() != 1 || !json.Valid(out.Bytes()) || logs.Len() != 0 {
		t.Fatal(code, calls.Load(), ctx.Err(), out.String(), logs.String())
	}
}

func TestTrafficReconnectResetsSequenceAndBusyFallsBackToPolling(t *testing.T) {
	t.Run("total", func(t *testing.T) { checkTrafficReconnect(t, false) })
	t.Run("adapters", func(t *testing.T) { checkTrafficReconnect(t, true) })
}

func checkTrafficReconnect(t *testing.T, perAdapter bool) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var logs bytes.Buffer
	out := sampleOutput{remaining: 3, cancel: cancel}
	method := "status"
	if perAdapter {
		method = "traffic"
	}
	sample := func(seq uint64) any {
		s := watchSample(seq)
		if perAdapter {
			return control.TrafficSnapshot{AutomationStatus: control.AutomationStatus(s), Adapters: []linkData{}}
		}
		return s
	}
	var oldCalls, newCalls atomic.Int32
	oldApp := testApplication("old", func(_ control.Request) (any, *control.Error) {
		if oldCalls.Add(1) == 1 {
			return sample(50), nil
		}
		return nil, control.Failure("stale", "restarted")
	})
	newApp := testApplication("new", func(req control.Request) (any, *control.Error) {
		switch newCalls.Add(1) {
		case 1:
			if req.Method != method {
				t.Errorf("reconnect must start with a fresh snapshot: %v", req)
			}
			return sample(1), nil
		case 2:
			if req.Method != method+".wait" {
				t.Errorf("did not resume long polling: %v", req)
			}
			return nil, control.Failure("busy", "slots full")
		default:
			if req.Method != method {
				t.Errorf("did not fall back to %s: %v", method, req)
			}
			return sample(2), nil
		}
	})
	connects := 0
	b := backend{connect: func(ctx context.Context) (agentclient.Application, control.Hello, error) {
		connects++
		if connects == 1 {
			return testBackend(oldApp, method, method+".wait").connect(ctx)
		}
		return testBackend(newApp, method, method+".wait").connect(ctx)
	}}
	code := watchTraffic(ctx, b, options{json: true, timeout: time.Minute, perAdapter: perAdapter}, &out, &logs)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if code != 0 || logs.Len() != 0 || connects != 2 || len(lines) != 3 ||
		!strings.Contains(lines[1], `"agentID":"new"`) || !strings.Contains(lines[1], `"reconnected":true`) ||
		!strings.Contains(lines[2], `"sequence":"2"`) {
		t.Fatal(code, connects, out.String(), logs.String())
	}
}

func TestTrafficStreamRejectsMissingSequenceAndHonoursRevocation(t *testing.T) {
	for _, tc := range []struct {
		err  *control.Error
		want int
	}{{nil, 7}, {control.Failure("forbidden", "revoked"), 4}} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		var out, logs bytes.Buffer
		app := testApplication("agent", func(control.Request) (any, *control.Error) {
			return json.RawMessage(`{}`), tc.err
		})
		code := watchTraffic(ctx, testBackend(app, "status", "status.wait"), options{json: true, timeout: time.Minute}, &out, &logs)
		cancel()
		if code != tc.want || !json.Valid(out.Bytes()) || logs.Len() != 0 {
			t.Fatal(code, out.String(), logs.String())
		}
	}
}
