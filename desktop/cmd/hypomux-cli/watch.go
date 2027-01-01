package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func watchTraffic(ctx context.Context, b backend, o options, w, errOut io.Writer) int {
	if o.duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, o.duration)
		defer cancel()
	}
	w, closeOutput := watchOutput(ctx, w)
	defer closeOutput()
	errOut, closeErrors := watchOutput(ctx, errOut)
	defer closeErrors()
	code := 0
	err := readTraffic(ctx, b, o, func(res output) bool {
		if ctx.Err() != nil {
			return false
		}
		code = report(w, errOut, o, res)
		return code == 0
	})
	if err != nil && ctx.Err() == nil {
		code = report(w, errOut, o, connectionFailure(err))
	}
	if ctx.Err() != nil {
		return 0
	}
	return code
}

// Both consumers share the same polling fallback, reconnect budget and sequence
// handling. Returning false from receive stops collection without another read.
func readTraffic(ctx context.Context, b backend, o options, receive func(output) bool) error {
	startup, cancel := context.WithTimeout(ctx, o.timeout)
	app, hello, err := b.connectCLI(startup)
	cancel()
	if err != nil {
		return err
	}
	var sequence uint64
	method := "status"
	if o.perAdapter {
		method = "traffic"
	}
	remaining := o.count
	var recoveryDeadline time.Time
	var reconnected, pollNext bool
	for ctx.Err() == nil {
		if !slices.Contains(hello.Methods, method) {
			if o.perAdapter {
				return control.Failure("version", "后台不支持该流量查询，请核对版本或使用普通 traffic watch")
			}
			return control.Failure("forbidden", "该后台未提供所需能力")
		}
		longPoll := !pollNext && slices.Contains(hello.Methods, method+".wait") && o.timeout > 5*time.Second
		pollNext = false
		var req control.Request
		if longPoll {
			req, err = control.NewRequest(method+".wait", sequence)
		} else {
			req, err = control.NewRequest(method)
		}
		if err != nil {
			return control.Failure("invalid", err.Error())
		}
		deadline := time.Now().Add(o.timeout)
		if !recoveryDeadline.IsZero() && recoveryDeadline.Before(deadline) {
			deadline = recoveryDeadline
		}
		call, cancel := context.WithDeadline(ctx, deadline)
		raw, err := app.Invoke(call, req)
		cancel()
		if ctx.Err() != nil {
			if !recoveryDeadline.IsZero() {
				return ctx.Err()
			}
			return nil
		}
		if err != nil {
			var detail *control.Error
			if longPoll && errors.As(err, &detail) && detail.Code == "busy" && recoveryDeadline.IsZero() {
				// Use the regular status endpoint when the subscription budget
				// is full. The polling delay also limits repeated attempts.
				pollNext = true
				continue
			}
			if !reconnectable(err) {
				return err
			}
			if recoveryDeadline.IsZero() {
				recoveryDeadline = time.Now().Add(o.timeout)
			}
			recovery, cancel := context.WithDeadline(ctx, recoveryDeadline)
			if reconnected {
				pause(recovery, 200*time.Millisecond)
			}
			next, nextHello, err := b.awaitAgent(recovery, nil, false)
			cancel()
			if err != nil {
				return err
			}
			if next.AgentID != app.AgentID {
				sequence = 0
			}
			app, hello, reconnected = next, nextHello, true
			// Obtain a fresh snapshot before returning to long polling.
			pollNext = true
			continue
		}
		var data any
		var next uint64
		if o.perAdapter {
			var traffic trafficData
			traffic, err = decode[trafficData](raw)
			data, next = traffic, traffic.Sequence
		} else {
			var sample statusData
			sample, err = decode[statusData](raw)
			data, next = sample, sample.Sequence
		}
		if err != nil {
			return control.Failure("protocol", err.Error())
		}
		if (longPoll && next == 0) || next < sequence {
			return control.Failure("protocol", "后台返回了无效的采样序号")
		}
		recoveryDeadline = time.Time{}
		if next == 0 || next != sequence {
			res := output{Status: "ok", Data: data, AgentID: app.AgentID, Reconnected: reconnected}
			if sequence != 0 && next > sequence {
				res.Skipped = next - sequence - 1
			}
			if !receive(res) {
				return nil
			}
			if remaining > 0 {
				remaining--
				if remaining == 0 {
					return nil
				}
			}
			sequence, reconnected = next, false
		}
		if !longPoll {
			pause(ctx, time.Second)
		}
	}
	// A completed duration is fine for an idle stream. A handshake alone
	// cannot confirm that our previous sampling session survived a disconnect.
	if !recoveryDeadline.IsZero() {
		return ctx.Err()
	}
	return nil
}

func pause(ctx context.Context, interval time.Duration) {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
