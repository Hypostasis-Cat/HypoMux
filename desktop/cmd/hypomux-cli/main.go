// hypomux-cli is a short-lived local Agent client.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

var version = "dev"

type backend struct {
	connect func(context.Context) (agentclient.Application, control.Hello, error)
	start   func(context.Context) (<-chan error, error)
}

func (b backend) connectCLI(ctx context.Context) (agentclient.Application, control.Hello, error) {
	app, hello, err := b.connect(ctx)
	if err == nil && hello.Role != control.CLI {
		err = control.Failure("peer", "后台未将此程序识别为 HypoMux CLI")
	}
	return app, hello, err
}

// awaitAgent waits within the caller's budget after a launch or a watch
// disconnect. A clean child exit can mean a concurrent launch won the pipe.
func (b backend) awaitAgent(ctx context.Context, exited <-chan error, stopOnAbsent bool) (agentclient.Application, control.Hello, error) {
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) && lastErr != nil {
				err = lastErr
			}
			return agentclient.Application{}, control.Hello{}, err
		}
		select {
		case err := <-exited:
			if err != nil {
				return agentclient.Application{}, control.Hello{}, fmt.Errorf("后台进程退出：%w", err)
			}
			exited = nil
		default:
		}
		app, hello, err := b.connectCLI(ctx)
		if err == nil || (stopOnAbsent && errors.Is(err, agentclient.ErrAgentAbsent)) || !reconnectable(err) {
			return app, hello, err
		}
		lastErr = err
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
		case err := <-exited:
			exited = nil
			if err != nil {
				timer.Stop()
				return app, hello, fmt.Errorf("后台进程退出：%w", err)
			}
		case <-timer.C:
		}
		timer.Stop()
	}
}

func reconnectable(err error) bool {
	if errors.Is(err, agentclient.ErrAgentAbsent) || errors.Is(err, agentclient.ErrInterrupted) || timedOut(err) {
		return true
	}
	var detail *control.Error
	return errors.As(err, &detail) && slices.Contains([]string{"busy", "stale", "closing"}, detail.Code)
}

func command(ctx context.Context, b backend, o options) output {
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	app, hello, err := b.connectCLI(ctx)
	var detail *control.Error
	if o.command.mode == launch && errors.As(err, &detail) && detail.Code == "busy" {
		app, hello, err = b.awaitAgent(ctx, nil, true)
	}
	if o.command.mode == launch && errors.Is(err, agentclient.ErrAgentAbsent) {
		if ctx.Err() != nil {
			return failed(ctx.Err(), "offline")
		}
		exited, startErr := b.start(ctx)
		if startErr != nil {
			return failed(startErr, "execution")
		}
		app, hello, err = b.awaitAgent(ctx, exited, false)
		if err != nil && ctx.Err() != nil {
			return failed(errors.New("等待 HypoMux 后台就绪超时或已取消"), "offline")
		}
	}
	if err != nil {
		if o.command.mode == query {
			return queryFailure(o, o.agentID, err)
		}
		return connectionFailure(err)
	}
	if o.command.mode == launch || o.command.mode == discover {
		return output{Status: "ok", AgentID: app.AgentID, Data: capabilitiesFor(hello)}
	}
	if o.agentID != "" && o.agentID != app.AgentID {
		res := failed(errors.New("原后台已更换，请核对当前网络状态"), "stale")
		res.AgentID, res.OperationID = o.agentID, o.operationID
		return res
	}
	method := o.command.method
	if !slices.Contains(hello.Methods, method) {
		res := failed(errors.New("该后台未提供所需能力"), "forbidden")
		res.AgentID = app.AgentID
		if o.command.mode == query {
			res.OperationID = o.operationID
		}
		return res
	}
	if o.command.mode == query {
		op, err := app.Get(ctx, o.operationID, o.wait)
		if err != nil {
			res := queryFailure(o, app.AgentID, err)
			if o.expectedStrategy == "" && o.wait && (timedOut(err) || errors.Is(err, context.Canceled)) {
				res.Status = "unknown"
				res.Error = control.Failure("pending", "尚未取得原操作的最终结果，请用同一操作 ID 再次查询")
			}
			return res
		}
		if o.expectedStrategy != "" {
			if detail := agentclient.ConfirmSchedulingReceipt(op, o.expectedStrategy); detail != nil {
				return queryFailure(o, app.AgentID, detail)
			}
		}
		return operationOutput(op, app.AgentID)
	}
	var req control.Request
	if o.command.mode == scheduling {
		req, err = control.NewRequest(method, o.strategy, o.dry)
	} else {
		req, err = control.NewRequest(method)
	}
	if err != nil {
		return failed(err, "invalid")
	}
	if o.mutation() {
		if o.operationID != "" {
			req.ID = o.operationID
		}
		op, err := app.Run(ctx, req, o.wait)
		var detail *control.Error
		if errors.As(err, &detail) && detail.Code == "pending" && detail.OperationID == req.ID {
			return output{Status: "unknown", AgentID: app.AgentID, OperationID: req.ID, Acceptance: "accepted", Error: detail}
		}
		if op.State == "unknown" || (op.State == "running" && err != nil) {
			return pending(op, app.AgentID, op.ID, err)
		}
		if op.ID != "" {
			return operationOutput(op, app.AgentID)
		}
		res := connectionFailure(err)
		res.AgentID = app.AgentID
		return res
	}
	raw, err := app.Invoke(ctx, req)
	if err != nil {
		res := connectionFailure(err)
		res.AgentID = app.AgentID
		return res
	}
	var data any
	switch o.command.mode {
	case status:
		data, err = decode[statusData](raw)
	case links:
		data, err = decode[[]linkData](raw)
	case scheduling:
		data, err = decode[schedulingPreview](raw)
	}
	if err != nil {
		return failed(err, "protocol")
	}
	return output{Status: "ok", AgentID: app.AgentID, Data: data}
}

func queryFailure(o options, agentID string, err error) output {
	res := connectionFailure(err)
	res.AgentID, res.OperationID = agentID, o.operationID
	if o.expectedStrategy != "" {
		switch res.Error.Code {
		case "pending", "busy", "timeout", "transport", "execution":
			return pending(control.Operation{}, agentID, o.operationID, err)
		}
	}
	return res
}

func capabilitiesFor(hello control.Hello) capabilities {
	data := capabilities{Hello: hello, Commands: []string{}, AvailableCommands: []string{}}
	for _, spec := range commands {
		if spec.mode == launch || slices.Contains(hello.Methods, spec.method) {
			data.Commands = append(data.Commands, spec.syntax())
			data.AvailableCommands = append(data.AvailableCommands, spec.path)
		}
	}
	return data
}

func runWithBackend(ctx context.Context, args []string, w, errOut io.Writer, b backend) int {
	o, err := parse(args)
	if err != nil {
		return report(w, errOut, o, failed(err, "invalid"))
	}
	if o.help {
		help := usage(o.helpTopic)
		if o.json {
			return report(w, errOut, o, output{Status: "ok", Data: help})
		}
		if _, err := io.WriteString(w, help); err != nil {
			return 7
		}
		return 0
	}
	switch o.command.mode {
	case showVersion:
		if o.json {
			return report(w, errOut, o, output{Status: "ok", Data: versionData{Version: version}})
		}
		if _, err := fmt.Fprintln(w, "hypomux-cli", version); err != nil {
			return 7
		}
		return 0
	case listCommands:
		return report(w, errOut, o, output{Status: "ok", Data: commandCatalog()})
	case watch:
		return watchTraffic(ctx, b, o, w, errOut)
	default:
		return report(w, errOut, o, command(ctx, b, o))
	}
}

func run(ctx context.Context, args []string, w, errOut io.Writer) int {
	client := agentclient.LocalClient()
	return runWithBackend(ctx, args, w, errOut, backend{
		connect: func(ctx context.Context) (agentclient.Application, control.Hello, error) {
			return agentclient.Connect(ctx, client)
		},
		start: agentclient.StartAgent,
	})
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

func decode[T any](raw json.RawMessage) (T, error) {
	var value T
	if len(raw) == 0 || string(raw) == "null" {
		return value, errors.New("后台响应缺少结果")
	}
	return value, json.Unmarshal(raw, &value)
}
