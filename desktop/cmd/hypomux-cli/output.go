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

type versionData struct {
	Version string `json:"version"`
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
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Required  bool     `json:"required,omitempty"`
	Values    []string `json:"values,omitempty"`
	Default   string   `json:"default,omitempty"`
	Maximum   string   `json:"maximum,omitempty"`
	Requires  string   `json:"requires,omitempty"`
	WriteOnly bool     `json:"writeOnly,omitempty"`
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
		case listCommands, showVersion:
			entry.Effect = "local"
		case launch:
			entry.Effect = "start-agent"
		case submit, scheduling:
			entry.Effect, entry.Approval = "write", "local-user"
			entry.Options = []catalogOption{wait, agentID, {Name: "--operation-id", Type: "string", Requires: agentID.Name}}
			if spec.mode == scheduling {
				entry.Effect = "preview-or-write"
				entry.PreviewOption = "--dry-run"
				for i := range entry.Options {
					entry.Options[i].WriteOnly = true
				}
				entry.Options = append(entry.Options,
					catalogOption{Name: "--strategy", Type: "enum", Required: true, Values: data.SchedulingStrategies},
					catalogOption{Name: entry.PreviewOption, Type: "boolean"},
				)
			}
		case query:
			entry.Positionals = []catalogOption{{Name: "operationID", Type: "string"}}
			entry.Options = []catalogOption{wait, agentID, {Name: "--operation-id", Type: "string"},
				{Name: "--expected-strategy", Type: "enum", Requires: agentID.Name, Values: data.SchedulingStrategies}}
			entry.ExactlyOneOf = []string{"operationID", "--operation-id"}
		case watch:
			entry.Options = []catalogOption{
				{Name: "--count", Type: "integer", Maximum: fmt.Sprint(maxWatchCount)},
				{Name: "--duration", Type: "duration", Maximum: maxWatchDuration.String()},
			}
		}
		data.Commands = append(data.Commands, entry)
	}
	return data
}

type statusData struct {
	CleanupPending bool      `json:"cleanup_pending,omitempty"`
	Sequence       uint64    `json:"sequence,omitempty,string"`
	Phase          string    `json:"phase"`
	Mode           string    `json:"mode"`
	Strategy       string    `json:"strategy"`
	Connected      bool      `json:"core_connected"`
	Stale          bool      `json:"stale"`
	Download       float64   `json:"download_bps"`
	Upload         float64   `json:"upload_bps"`
	Connections    int       `json:"connections"`
	SessionBytes   int64     `json:"session_bytes,string"`
	SampledAt      time.Time `json:"sampled_at"`
}

type linkData struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	Allowed     bool    `json:"allowed"`
	Selected    bool    `json:"selected"`
	Weight      int     `json:"weight"`
	Download    float64 `json:"download_bps"`
	Upload      float64 `json:"upload_bps"`
	Connections int     `json:"connections"`
}

type schedulingResult struct {
	Strategy string `json:"strategy"`
}

type schedulingPreview struct {
	schedulingResult
	Current             string `json:"current"`
	RequiresApproval    bool   `json:"requires_approval"`
	ExistingConnections string `json:"existing_connections"`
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
		res.StartedAt = &op.Started
		message = "后台已接受操作，尚无最终结果。请查询原操作"
	}
	var detail *control.Error
	if errors.As(cause, &detail) {
		message += "。原因：" + detail.Message
	}
	res.Error = control.Failure("pending", message)
	return res
}

func operationOutput(op control.Operation, agentID string) output {
	res := output{Status: op.State, AgentID: agentID, OperationID: op.ID, Acceptance: "accepted", Error: op.Error,
		StartedAt: &op.Started, FinishedAt: op.Finished}
	if op.State != "succeeded" {
		return res
	}
	var err error
	switch op.Method {
	case "network.start", "network.stop":
		res.Data, err = decode[statusData](op.Result)
	case "scheduling.set":
		res.Data, err = decode[schedulingResult](op.Result)
	default:
		err = errors.New("后台返回了未知的操作类型")
	}
	if err != nil {
		res.Error = control.Failure("protocol", err.Error())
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
		if _, err := fmt.Fprintln(errOut, res.Error.Message); err != nil {
			return 7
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
	if data, ok := res.Data.(statusData); ok && res.OperationID == "" {
		notice := ""
		if data.Stale {
			notice += " · 数据已过期"
		}
		if data.CleanupPending {
			notice += " · 网络需要清理"
		}
		if res.Reconnected {
			notice += " · 已重新连接后台"
		}
		if res.Skipped != 0 {
			notice += fmt.Sprintf(" · 跳过 %d 个状态序号", res.Skipped)
		}
		if _, err := fmt.Fprintf(w, "%s · %s · %s   ↓ %.2f MB/s   ↑ %.2f MB/s   %d 个连接%s\n", data.Phase, data.Mode, data.Strategy, data.Download/1e6, data.Upload/1e6, data.Connections, notice); err != nil {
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
