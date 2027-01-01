// hypomux-cli is a short-lived local Agent client.
package main

import (
	"context"
	_ "embed"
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
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/releaseversion"
)

var version = "dev"

//go:embed skills/hypomux/SKILL.md
var skillMarkdown string

type skillData struct {
	Name     string `json:"name"`
	Markdown string `json:"markdown"`
}

func (s skillData) text() string { return s.Markdown }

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
	if o.command.mode == versionInfo {
		// A slow optional lookup must not stall the local version command.
		o.timeout = min(o.timeout, 2*time.Second)
	}
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	app, hello, err := b.connectCLI(ctx)
	if o.command.mode == versionInfo || o.command.mode == doctor {
		return inspectInstallation(ctx, o.command.mode, app, hello, err)
	}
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
	if o.agentID != "" && o.agentID != app.AgentID {
		res := failed(errors.New("原后台已更换，请核对当前网络状态"), "stale")
		res.AgentID, res.OperationID = o.agentID, o.operationID
		return res
	}
	if o.command.mode == launch || o.command.mode == discover {
		return output{Status: "ok", AgentID: app.AgentID, Data: capabilitiesFor(hello)}
	}
	if o.command.mode == permissions {
		return output{Status: "ok", AgentID: app.AgentID, Data: permissionsFor(hello)}
	}
	method := o.command.method
	if !slices.Contains(hello.Methods, method) {
		res := failed(errors.New("该后台未提供所需能力"), "forbidden")
		if slices.Contains(hello.DisabledMethods, method) {
			res = failed(errors.New("桌面端已禁用此功能，请查看「设置 → 高级网络 → 本地自动化」"), "forbidden")
		} else if method != "operation.get" {
			switch o.command.mode {
			case proxy, probe, preflight, support, settings, configure, gateway, steam, rules, query, hotspot, sharing, natSummary, natProbe, firewall, wfp:
				res = failed(errors.New("当前后台未提供该命令，请用 capabilities 查看支持范围"), "version")
			}
		}
		res.AgentID = app.AgentID
		if o.command.mode == query {
			res.OperationID = o.operationID
		}
		return res
	}
	if o.command.mode == query {
		if method == "operation.current" {
			if !slices.Contains(hello.Methods, "operation.get") {
				return failed(errors.New("当前后台无法查询回执"), "version")
			}
			req, _ := control.NewRequest(method)
			raw, err := app.Invoke(ctx, req)
			if err != nil {
				return connectionFailure(err)
			}
			last, err := decode[latestData](raw, "operation_id")
			if err != nil || len(last.ID) > 96 {
				return failed(errors.New("后台操作标识无效"), "protocol")
			}
			if last.ID == "" {
				return output{Status: "ok", AgentID: app.AgentID, Data: last}
			}
			o.operationID = last.ID
		}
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
		return operationOutput(op, app.AgentID, options{})
	}
	var req control.Request
	if o.sessionID != "" {
		if !hello.SessionStop {
			return failed(errors.New("当前后台不支持按聚合会话停止，未发送停止请求"), "version")
		}
		req, err = control.NewRequest(method, o.sessionID)
	} else if o.command.mode == configure {
		req, err = control.NewRequest(method, o.edit, o.dry)
	} else if o.command.mode == sharing {
		req, err = control.NewRequest(method, o.dry)
	} else if o.command.mode == natProbe {
		req, err = control.NewRequest(method, o.adapterIDs[0])
	} else if o.command.mode == scheduling {
		req, err = control.NewRequest(method, o.strategy, o.dry)
	} else if len(o.adapterIDs) > 0 {
		req, err = control.NewRequest(method, o.adapterIDs)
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
			return operationOutput(op, app.AgentID, o)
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
		data, err = decode[linkList](raw)
	case settings:
		data, err = decode[networkData](raw)
	case configure:
		data, err = decodeChange(raw, o.edit, true)
	case gateway:
		data, err = decode[gatewayData](raw, "alternate_in_use")
	case steam:
		data, err = decode[steamData](raw, "configured", "enabled", "available", "recognized", "effective_replacements", "fallbacks", "transfer_failures", "switched_bytes", "original_bytes")
	case rules:
		data, err = decode[rulesData](raw, "total", "enabled", "process", "domain", "ip", "subscriptions", "enabled_subscriptions", "pending_downloads")
	case hotspot:
		data, err = decodeHotspot(raw, "")
	case sharing:
		data, err = decodeSharingPreview(raw, method)
	case natSummary, natProbe:
		var result natData
		result, err = decode[natData](raw, "host_firewall_limited", "attempts", "duration_ms")
		if err == nil && o.command.mode == natProbe && (result.Adapter != o.adapterIDs[0] || (result.State != "completed" && result.State != "inconclusive")) {
			err = errors.New("后台 NAT 检测结果与所选网卡或请求不匹配")
		}
		data = result
	case firewall:
		data, err = decode[firewallData](raw, "supported", "enabled", "allowed")
	case wfp:
		data, err = decode[wfpData](raw, "supported", "engine_available", "strict_route", "remembered_failure", "checked_at")
	case proxy:
		data, err = decode[proxyData](raw, "active", "stale", "system_proxy_takeover")
	case probe:
		var result diagnosticData
		result, err = decode[diagnosticData](raw)
		if err == nil && method == "diagnostics.probe" && !result.matches(o.adapterIDs) {
			err = errors.New("后台体检结果未完成或与所选网卡不匹配")
		}
		data = result
	case preflight:
		data, err = decode[preflightData](raw, "ready")
	case support:
		var summary reportData
		summary, err = decode[reportData](raw)
		summary.CLI = releaseversion.CurrentVersion
		data = summary
	case scheduling:
		var preview schedulingPreview
		preview, err = decode[schedulingPreview](raw, "requires_approval")
		if err == nil && (preview.Strategy != o.strategy || !control.ValidSchedulingStrategy(preview.Current) ||
			!slices.Contains([]string{"none", "retained"}, preview.ExistingConnections)) {
			err = errors.New("调度预览缺少必要字段或与请求不匹配")
		}
		data = preview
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
		if spec.method == "" || slices.Contains(hello.Methods, spec.method) {
			if spec.mode == watch && !slices.Contains(hello.Methods, "traffic") {
				spec.arguments = "[--count N] [--duration DURATION]"
			}
			if spec.mode == scheduling && !slices.Contains(hello.Methods, "network.configure") {
				spec.arguments = "--strategy NAME [--wait | --dry-run]"
			}
			if spec.method == "network.stop" && !hello.SessionStop {
				spec.arguments = "[--wait]"
			}
			if spec.method == "operation.current" && !slices.Contains(hello.Methods, "operation.get") {
				continue
			}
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
	case versionInfo:
		if !o.withAgent {
			if o.json {
				return report(w, errOut, o, output{Status: "ok", Data: localVersion()})
			}
			if _, err := fmt.Fprintln(w, "hypomux-cli", version, "· 控制协议", control.Version); err != nil {
				return 7
			}
			return 0
		}
	case listCommands:
		return report(w, errOut, o, output{Status: "ok", Data: commandCatalog()})
	case showSkill:
		return report(w, errOut, o, output{Status: "ok", Data: skillData{Name: "hypomux", Markdown: skillMarkdown}})
	case watch:
		return watchTraffic(ctx, b, o, w, errOut)
	case summary:
		return report(w, errOut, o, summarizeTraffic(ctx, b, o))
	}
	if !o.json && o.needsApproval() {
		if _, err := fmt.Fprintln(errOut, "请求需要本机确认，请留意 HypoMux 确认框（最多 45 秒）。"); err != nil {
			return 7
		}
	}
	return report(w, errOut, o, command(ctx, b, o))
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

func decode[T any](raw json.RawMessage, required ...string) (T, error) {
	var value T
	if len(raw) == 0 || string(raw) == "null" {
		return value, errors.New("后台响应缺少结果")
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return value, errors.New("后台结果格式无效")
	}
	// A missing or null decision must not silently become false. Only
	// commands with mandatory zero-valued fields need this presence check.
	if len(required) != 0 {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return value, errors.New("后台响应不是有效对象")
		}
		for _, key := range required {
			if field := fields[key]; len(field) == 0 || string(field) == "null" {
				return value, fmt.Errorf("后台响应缺少字段 %s", key)
			}
		}
	}
	if checked, ok := any(value).(interface{ validate() error }); ok {
		return value, checked.validate()
	}
	return value, nil
}
