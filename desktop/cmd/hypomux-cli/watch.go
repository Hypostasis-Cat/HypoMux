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
	emit := func(res output) int {
		if ctx.Err() != nil {
			return 0
		}
		code := report(w, errOut, o, res)
		if ctx.Err() != nil {
			return 0
		}
		return code
	}
	startup, cancel := context.WithTimeout(ctx, o.timeout)
	app, hello, err := b.connectCLI(startup)
	cancel()
	if err != nil {
		return emit(connectionFailure(err))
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
				return emit(failed(errors.New("后台不支持该流量查询，请核对版本或使用普通 traffic watch"), "version"))
			}
			return emit(failed(errors.New("该后台未提供所需能力"), "forbidden"))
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
			return emit(failed(err, "invalid"))
		}
		deadline := time.Now().Add(o.timeout)
		if !recoveryDeadline.IsZero() && recoveryDeadline.Before(deadline) {
			deadline = recoveryDeadline
		}
		call, cancel := context.WithDeadline(ctx, deadline)
		raw, err := app.Invoke(call, req)
		cancel()
		if ctx.Err() != nil {
			return 0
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
				return emit(connectionFailure(err))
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
			if ctx.Err() != nil {
				return 0
			}
			if err != nil {
				return emit(connectionFailure(err))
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
			return emit(failed(err, "protocol"))
		}
		if (longPoll && next == 0) || next < sequence {
			return emit(failed(errors.New("后台返回了无效的采样序号"), "protocol"))
		}
		recoveryDeadline = time.Time{}
		if next == 0 || next != sequence {
			res := output{Status: "ok", Data: data, AgentID: app.AgentID, Reconnected: reconnected}
			if sequence != 0 && next > sequence {
				res.Skipped = next - sequence - 1
			}
			if code := emit(res); code != 0 {
				return code
			}
			if remaining > 0 {
				remaining--
				if remaining == 0 {
					return 0
				}
			}
			sequence, reconnected = next, false
		}
		if !longPoll {
			pause(ctx, time.Second)
		}
	}
	return 0
}

func pause(ctx context.Context, interval time.Duration) {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
