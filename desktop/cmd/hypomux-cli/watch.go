package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func watchTraffic(ctx context.Context, client agentclient.Client, o options, w, errOut io.Writer) int {
	startup, cancel := context.WithTimeout(ctx, o.timeout)
	app, hello, err := agentclient.Connect(startup, client)
	cancel()
	if err != nil {
		if ctx.Err() != nil {
			return 0
		}
		return report(w, errOut, o, failed(err, "offline"))
	}
	if !slices.Contains(hello.Methods, "status") {
		return report(w, errOut, o, failed(errors.New("该后台未提供所需能力"), "forbidden"))
	}
	// Older Agents support status only. Respect a shorter user deadline by
	// polling when it cannot accommodate a five-second server long poll.
	subscribe := slices.Contains(hello.Methods, "status.wait") && o.timeout > 5*time.Second
	return streamTraffic(ctx, app.Invoke, subscribe, o, w, errOut)
}

// One handshake per subscription. A restarted Agent rejects the pinned
// identity instead of mixing two sessions' counters in one stream.
func streamTraffic(ctx context.Context, invoke func(context.Context, control.Request) (json.RawMessage, error), subscribe bool, o options, w, errOut io.Writer) int {
	var sequence uint64
	for ctx.Err() == nil {
		method, args := "status", []any(nil)
		if subscribe {
			method, args = "status.wait", []any{sequence}
		}
		req, err := control.NewRequest(method, args...)
		if err != nil {
			return report(w, errOut, o, failed(err, "invalid"))
		}
		call, cancel := context.WithTimeout(ctx, o.timeout)
		raw, err := invoke(call, req)
		cancel()
		if ctx.Err() != nil {
			return 0
		}
		if err != nil {
			return report(w, errOut, o, failed(err, "offline"))
		}
		if subscribe {
			var next struct {
				Sequence uint64 `json:"sequence,string"`
			}
			if json.Unmarshal(raw, &next) != nil || next.Sequence == 0 || next.Sequence < sequence {
				return report(w, errOut, o, failed(errors.New("后台返回了无效的采样序号"), "version"))
			}
			if next.Sequence == sequence {
				continue
			}
			sequence = next.Sequence
		}
		if code := report(w, errOut, o, output{Status: "ok", Data: raw}); code != 0 {
			return code
		}
		if !subscribe {
			select {
			case <-ctx.Done():
				return 0
			case <-time.After(time.Second):
			}
		}
	}
	return 0
}
