package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestTrafficStreamSkipsDuplicateSnapshotsAndResynchronizes(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out, logs bytes.Buffer
	samples := []uint64{1, 1, 15}
	calls := 0
	code := streamTraffic(ctx, func(c context.Context, req control.Request) (json.RawMessage, error) {
		if _, bounded := c.Deadline(); !bounded {
			t.Fatal("unbounded request")
		}
		expected := []string{"0", "1", "1", "15"}
		if req.Method != "status.wait" || len(req.Params) != 1 || string(req.Params[0]) != expected[calls] {
			t.Fatal(req)
		}
		if calls == len(samples) {
			cancel()
			return nil, c.Err()
		}
		next := samples[calls]
		calls++
		return fmt.Appendf(nil, `{"sequence":"%d","session_bytes":"19000000000000001","stale":false}`, next), nil
	}, true, options{method: "status", json: true, timeout: time.Minute}, &out, &logs)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if code != 0 || logs.Len() != 0 || len(lines) != 2 || !strings.Contains(lines[1], `"sequence":"15"`) {
		t.Fatal(code, out.String(), logs.String())
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) || !strings.Contains(line, `"session_bytes":"19000000000000001"`) {
			t.Fatal(line)
		}
	}
}

func TestTrafficStreamRejectsMissingSequenceAndHonoursRevocation(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{{nil, 2}, {control.Failure("forbidden", "revoked"), 4}, {control.Failure("stale", "restarted"), 5}} {
		var out, logs bytes.Buffer
		code := streamTraffic(t.Context(), func(context.Context, control.Request) (json.RawMessage, error) {
			return json.RawMessage(`{}`), tc.err
		}, true, options{json: true, timeout: time.Second}, &out, &logs)
		if code != tc.want || !json.Valid(out.Bytes()) || logs.Len() != 0 {
			t.Fatal(code, out.String(), logs.String())
		}
	}
}
