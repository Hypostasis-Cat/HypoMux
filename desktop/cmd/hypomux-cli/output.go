package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

// Version 1 projects Agent replies into CLI-owned fields.
type output struct {
	Schema      int            `json:"schemaVersion"`
	ExitCode    int            `json:"exitCode"`
	Status      string         `json:"status"`
	AgentID     string         `json:"agentID,omitempty"`
	OperationID string         `json:"operationID,omitempty"`
	Acceptance  string         `json:"acceptance,omitempty"`
	Method      string         `json:"method,omitempty"`
	StartedAt   *time.Time     `json:"startedAt,omitempty"`
	FinishedAt  *time.Time     `json:"finishedAt,omitempty"`
	Reconnected bool           `json:"reconnected,omitempty"`
	Skipped     uint64         `json:"skippedSequences,omitempty,string"`
	Data        any            `json:"data,omitempty"`
	Error       *control.Error `json:"error,omitempty"`
	Next        *nextAction    `json:"next,omitempty"`
}

type capabilities struct {
	control.Hello
	Commands          []string `json:"commands"`
	AvailableCommands []string `json:"availableCommands"`
}

type catalog struct {
	Commands             []catalogEntry  `json:"commands"`
	SchedulingStrategies []string        `json:"schedulingStrategies"`
	GlobalOptions        []catalogOption `json:"globalOptions"`
}

type catalogEntry struct {
	Command       string          `json:"command"`
	Usage         string          `json:"usage"`
	Effect        string          `json:"effect"`
	Description   string          `json:"description"`
	Streaming     bool            `json:"streaming,omitempty"`
	Argv          []string        `json:"argv"`
	Positionals   []catalogOption `json:"positionals"`
	Options       []catalogOption `json:"options"`
	ExactlyOneOf  []string        `json:"exactlyOneOf,omitempty"`
	Approval      string          `json:"approval"`
	PreviewOption string          `json:"previewOption,omitempty"`
}

type catalogOption struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Required   bool     `json:"required,omitempty"`
	Values     []string `json:"values,omitempty"`
	Default    string   `json:"default,omitempty"`
	Maximum    string   `json:"maximum,omitempty"`
	Requires   string   `json:"requires,omitempty"`
	WriteOnly  bool     `json:"writeOnly,omitempty"`
	Repeatable bool     `json:"repeatable,omitempty"`
	Multiple   bool     `json:"multiple,omitempty"`
}

func commandCatalog() catalog {
	data := catalog{
		Commands:             make([]catalogEntry, 0, len(commands)),
		SchedulingStrategies: control.SchedulingStrategies(),
		GlobalOptions: []catalogOption{
			{Name: "--json", Type: "boolean"},
			{Name: "--timeout", Type: "duration", Default: defaultTimeout.String(), Maximum: maxTimeout.String()},
			{Name: "--help", Type: "boolean"},
		},
	}
	wait := catalogOption{Name: "--wait", Type: "boolean"}
	agentID := catalogOption{Name: "--agent-id", Type: "string"}
	for _, spec := range commands {
		entry := catalogEntry{
			Command: spec.path, Usage: spec.syntax(), Description: spec.description,
			Argv: strings.Fields(spec.path), Streaming: spec.mode == watch,
			Effect: "read", Approval: "none", Options: []catalogOption{}, Positionals: []catalogOption{},
		}
		switch spec.mode {
		case listCommands, versionInfo, showSkill:
			entry.Effect = "local"
			if spec.mode == versionInfo {
				entry.Options = []catalogOption{{Name: "--agent", Type: "boolean"}}
			}
		case launch:
			entry.Effect = "start-agent"
		case submit, scheduling, configure, sharing:
			entry.Effect, entry.Approval = "write", "local-user"
			entry.Options = []catalogOption{wait, agentID, {Name: "--operation-id", Type: "string", Requires: agentID.Name}}
			if spec.mode == submit {
				if spec.method == "network.stop" {
					entry.Options = append(entry.Options, catalogOption{Name: "--session-id", Type: "string"})
				}
				break
			}
			entry.Effect, entry.PreviewOption = "preview-or-write", "--dry-run"
			entry.Options[0].WriteOnly = true
			entry.Options[2].WriteOnly = true
			entry.Options = append(entry.Options, catalogOption{Name: entry.PreviewOption, Type: "boolean"})
			modes := []string{"proxy", "tun"}
			switch spec.path {
			case "mode set":
				entry.Positionals = []catalogOption{{Name: "mode", Type: "enum", Required: true, Values: modes}}
			case "adapters select":
				entry.Positionals = []catalogOption{{Name: "adapterID", Type: "string", Required: true, Repeatable: true}}
			case "adapters weight":
				entry.Positionals = []catalogOption{{Name: "adapterID", Type: "string", Required: true}, {Name: "weight", Type: "integer", Required: true, Maximum: "100"}}
			case "configure", "scheduling set":
				entry.Options = append(entry.Options,
					catalogOption{Name: "--strategy", Type: "enum", Required: spec.mode == scheduling, Values: data.SchedulingStrategies},
					catalogOption{Name: "--weight", Type: "string", Repeatable: true})
				if spec.mode == configure {
					entry.Options = append(entry.Options, catalogOption{Name: "--mode", Type: "enum", Values: modes}, catalogOption{Name: "--adapters", Type: "string", Multiple: true})
				}
			}
		case probe, natProbe:
			if spec.method != "diagnostics.summary" {
				entry.Effect, entry.Approval = "probe", "local-user"
				entry.Options = []catalogOption{agentID, {Name: "--adapter", Type: "string", Required: spec.mode == natProbe, Repeatable: spec.mode == probe}}
			}
		case query:
			entry.Options = []catalogOption{wait, agentID}
			if spec.method == "operation.get" {
				entry.Positionals = []catalogOption{{Name: "operationID", Type: "string"}}
				entry.Options = append(entry.Options, catalogOption{Name: "--operation-id", Type: "string"},
					catalogOption{Name: "--expected-strategy", Type: "enum", Requires: agentID.Name, Values: data.SchedulingStrategies})
				entry.ExactlyOneOf = []string{"operationID", "--operation-id"}
			}
		case watch, summary:
			entry.Options = []catalogOption{
				{Name: "--count", Type: "integer", Maximum: fmt.Sprint(maxWatchCount)},
				{Name: "--duration", Type: "duration", Maximum: maxWatchDuration.String()},
			}
			if spec.mode == watch {
				entry.Options = append(entry.Options, catalogOption{Name: "--per-adapter", Type: "boolean"})
			} else {
				entry.Options[0].Default = fmt.Sprint(summaryCount)
				entry.Options[1].Default = summaryDuration.String()
			}
		}
		data.Commands = append(data.Commands, entry)
	}
	return data
}

type statusData control.AutomationStatus

func (s statusData) validate() error {
	if strings.TrimSpace(s.Phase) == "" || (s.Mode != "proxy" && s.Mode != "tun") ||
		strings.TrimSpace(s.Strategy) == "" || s.SampledAt.IsZero() || s.Download < 0 ||
		s.Upload < 0 || s.SessionBytes < 0 || s.Connections < 0 {
		return errors.New("后台状态缺少必要字段或采样数据无效")
	}
	return nil
}

type linkData = control.AutomationLink

type schedulingResult struct {
	Strategy string `json:"strategy"`
}

func (s schedulingResult) validate() error {
	if !control.ValidSchedulingStrategy(s.Strategy) {
		return errors.New("后台未返回有效的调度策略")
	}
	return nil
}

type schedulingPreview struct {
	schedulingResult
	Current             string `json:"current"`
	RequiresApproval    bool   `json:"requires_approval"`
	ExistingConnections string `json:"existing_connections"`
}

func (s schedulingResult) text() string {
	return "调度策略已更新为 " + s.Strategy + "\n"
}

func (p schedulingPreview) text() string {
	effect := "仅保存供下次启动使用"
	if p.ExistingConnections == "retained" {
		effect = "应用于新连接，保留已有连接"
	}
	if p.RequiresApproval {
		effect += "。提交时需本机确认"
	}
	return fmt.Sprintf("仅预览 · 调度策略 %s → %s · %s。\n", p.Current, p.Strategy, effect)
}

func (c capabilities) text() string {
	return "Agent ID " + c.AgentID + "\n可用命令\n  " + strings.Join(c.Commands, "\n  ") + "\n"
}

func failed(err error, code string) output {
	var detail *control.Error
	if !errors.As(err, &detail) {
		if err == nil {
			err = errors.New("后台未返回操作回执")
		}
		detail = control.Failure(code, err.Error())
	}
	return output{Status: "failed", Error: detail}
}

func timedOut(err error) bool {
	var timeout net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout())
}

func connectionFailure(err error) output {
	switch {
	case errors.Is(err, agentclient.ErrAgentAbsent):
		return failed(err, "offline")
	case timedOut(err):
		return failed(err, "timeout")
	case errors.Is(err, agentclient.ErrInterrupted):
		return failed(fmt.Errorf("%w。请确认 CLI 使用安装目录中的原始文件名，且与后台位于同一登录会话", err), "transport")
	default:
		return failed(err, "execution")
	}
}

func pending(op control.Operation, agentID, id string, cause error) output {
	res := output{Status: "unknown", AgentID: agentID, OperationID: id, Acceptance: "unknown"}
	message := "提交结果待确认。先查询原操作，查不到时核对当前网络状态"
	if op.State == "running" {
		res.Status, res.Acceptance = "running", "accepted"
		res.Method, res.StartedAt = op.Method, &op.Started
		message = "后台已接受操作，尚无最终结果。请查询原操作"
	}
	var detail *control.Error
	if errors.As(cause, &detail) {
		message += "。原因：" + detail.Message
	}
	res.Error = control.Failure("pending", message)
	return res
}

func operationOutput(op control.Operation, agentID string, request options) output {
	res := output{
		Status: op.State, AgentID: agentID, OperationID: op.ID, Acceptance: "accepted", Error: op.Error,
		Method: op.Method, StartedAt: &op.Started, FinishedAt: op.Finished,
	}
	if op.State != "succeeded" {
		return res
	}
	var err error
	switch op.Method {
	case "network.start", "network.stop":
		var state statusData
		state, err = decode[statusData](op.Result)
		if err == nil && (state.Stale || state.CleanupPending ||
			op.Method == "network.stop" && state.Phase != "stopped" ||
			op.Method == "network.start" && state.Phase != "running" && state.Phase != "degraded") {
			err = errors.New("聚合启停回执与请求不符")
		}
		res.Data = state
	case "network.configure":
		res.Data, err = decodeChange(op.Result, request.edit, false)
	case "sharing.start", "sharing.stop":
		res.Data, err = decodeHotspot(op.Result, op.Method)
	case "scheduling.set":
		var changed schedulingResult
		changed, err = decode[schedulingResult](op.Result)
		if err == nil && request.strategy != "" && changed.Strategy != request.strategy {
			err = errors.New("后台调度策略与请求不匹配")
		}
		res.Data = changed
	default:
		err = errors.New("后台返回了未知的操作类型")
	}
	if err != nil {
		res.Status = "failed"
		res.Error = control.Failure("protocol", err.Error()+"。请查询原操作并核对当前状态，避免重复提交")
		res.Data = nil
	}
	return res
}

type nextAction struct {
	Action string   `json:"action"`
	Argv   []string `json:"argv,omitempty"`
}

func nextFor(res output, expectedStrategy string) *nextAction {
	code := ""
	if res.Error != nil {
		code = res.Error.Code
	}
	if res.AgentID != "" && res.OperationID != "" &&
		(res.Status == "running" || code == "pending" || code == "busy" || code == "timeout" || code == "transport") {
		args := []string{
			"operation", "get", "--agent-id=" + res.AgentID, "--operation-id=" + res.OperationID, "--json",
		}
		if expectedStrategy != "" {
			args = append(args, "--expected-strategy="+expectedStrategy)
		}
		return &nextAction{Action: "query-operation", Argv: args}
	}
	switch code {
	case "stale", "unknown", "conflict", "cleanup":
		return &nextAction{Action: "read-status", Argv: []string{"status", "--json"}}
	case "offline":
		return &nextAction{Action: "check-agent"}
	case "forbidden", "denied", "approval_required", "peer":
		return &nextAction{Action: "check-local-access"}
	case "version":
		return &nextAction{Action: "check-version"}
	}
	return nil
}

func exitCode(e *control.Error) int {
	if e == nil {
		return 0
	}
	switch e.Code {
	case "invalid", "version":
		return 2
	case "offline":
		return 3
	case "forbidden", "denied", "approval_required", "peer":
		return 4
	case "conflict", "busy", "stale", "closing", "unknown":
		return 5
	case "pending":
		return 6
	case "cleanup":
		return 8
	default:
		return 7
	}
}

func report(w, errOut io.Writer, o options, res output) int {
	res.Schema = 1
	if res.Error != nil {
		detail := *res.Error
		detail.Hint = errorHint(detail.Code)
		res.Error = &detail
	}
	code := exitCode(res.Error)
	if o.json {
		res.ExitCode = code
		expectedStrategy := o.expectedStrategy
		if o.command.mode == scheduling {
			expectedStrategy = o.strategy
		}
		res.Next = nextFor(res, expectedStrategy)
		if err := json.NewEncoder(w).Encode(res); err != nil {
			return 7
		}
		return code
	}
	if res.Error != nil {
		if d, ok := res.Data.(doctorData); ok {
			if _, err := io.WriteString(w, d.text()); err != nil {
				return 7
			}
		}
		if _, err := fmt.Fprintln(errOut, res.Error.Message); err != nil {
			return 7
		}
		if res.Error.Hint != "" {
			if _, err := fmt.Fprintln(errOut, res.Error.Hint); err != nil {
				return 7
			}
		}
		if res.OperationID != "" {
			if _, err := fmt.Fprintf(errOut, "%s · 操作 ID %s · Agent ID %s\n", res.Status, res.OperationID, res.AgentID); err != nil {
				return 7
			}
		}
		return code
	}
	if res.OperationID != "" {
		if _, err := fmt.Fprintf(w, "%s · 操作 ID %s · Agent ID %s\n", res.Status, res.OperationID, res.AgentID); err != nil {
			return 7
		}
	}
	if res.Data == nil {
		return code
	}
	var text string
	switch data := res.Data.(type) {
	case statusData:
		text = statusLine(data, res)
		if data.SessionID != "" && o.command.mode != watch {
			text += "聚合会话 ID " + data.SessionID
			if data.StartedNewSession != nil && !*data.StartedNewSession {
				text += " · 已沿用原会话"
			}
			text += "\n"
		}
	case trafficData:
		text = statusLine(statusData(data.AutomationStatus), res) + linkList(data.Adapters).text()
	case interface{ text() string }:
		text = data.text()
	}
	if text != "" {
		if _, err := io.WriteString(w, text); err != nil {
			return 7
		}
		return code
	}
	printer := json.NewEncoder(w)
	printer.SetIndent("", "  ")
	if err := printer.Encode(res.Data); err != nil {
		return 7
	}
	return code
}
