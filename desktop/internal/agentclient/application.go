package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentpeer"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/maintenance"
)

// A short-lived client pins the Agent instance during a mutation. In
// particular, a retry cannot turn into a new start after an Agent restart.
type Application struct {
	Client  Client
	AgentID string
}

func Connect(ctx context.Context, client Client) (Application, control.Hello, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var hello control.Hello
	req, err := control.NewRequest("hello")
	if err != nil {
		return Application{}, hello, err
	}
	reply, err := client.Request(ctx, req)
	if err != nil {
		return Application{}, hello, err
	}
	if err := json.Unmarshal(reply.Result, &hello); err != nil {
		return Application{}, control.Hello{}, control.Failure("protocol", "无法读取后台握手响应")
	}
	// Bind the session only to an identity confirmed by both envelopes.
	if hello.AgentID != reply.AgentID || !slices.Contains(hello.Methods, "hello") {
		return Application{}, control.Hello{}, control.Failure("protocol", "无效的后台握手响应")
	}
	switch hello.Role {
	case control.Launcher, control.Desktop, control.CLI, control.MCP:
	default:
		return Application{}, control.Hello{}, control.Failure("peer", "后台未识别此客户端")
	}
	if hello.MaxFrame < control.MaxFrame {
		return Application{}, control.Hello{}, control.VersionError()
	}
	return Application{Client: client, AgentID: reply.AgentID}, hello, nil
}

func (a Application) Invoke(ctx context.Context, r control.Request) (json.RawMessage, error) {
	r.AgentID = a.AgentID
	resp, err := a.Client.Request(ctx, r)
	return resp.Result, err
}

func (a Application) Get(ctx context.Context, id string, wait bool) (control.Operation, error) {
	req, err := control.NewRequest("operation.get", id, wait)
	if err != nil {
		return control.Operation{}, err
	}
	raw, err := a.Invoke(ctx, req)
	var op control.Operation
	if err == nil {
		err = json.Unmarshal(raw, &op)
	}
	if err == nil && !validOperation(op, id, wait) {
		return control.Operation{}, errors.New("操作查询结果与请求不匹配或状态无效")
	}
	return op, err
}

func validOperation(op control.Operation, id string, terminal bool) bool {
	if op.ID == "" || op.ID != id || op.Method == "" || op.Started.IsZero() {
		return false
	}
	finished := op.Finished != nil && !op.Finished.IsZero()
	switch op.State {
	case "running":
		return !terminal && op.Error == nil && op.Finished == nil && len(op.Result) == 0
	case "succeeded":
		return finished && op.Error == nil && len(op.Result) != 0 && string(op.Result) != "null"
	case "failed", "canceled":
		return finished && op.Error != nil && op.Error.Code != "" && len(op.Result) == 0
	default:
		return false
	}
}

// ConfirmSchedulingReceipt checks whether a lookup proves which strategy was submitted.
func ConfirmSchedulingReceipt(op control.Operation, strategy string) *control.Error {
	var receipt struct {
		Strategy string `json:"strategy"`
	}
	if op.Method != "scheduling.set" || op.State != "succeeded" || !control.ValidSchedulingStrategy(strategy) ||
		json.Unmarshal(op.Result, &receipt) != nil || !control.ValidSchedulingStrategy(receipt.Strategy) {
		return control.Failure("pending", "操作查询结果无法核实本次调度策略")
	}
	if receipt.Strategy != strategy {
		return control.Failure("conflict", "操作 ID 已用于其他调度策略")
	}
	return nil
}

// Run submits once. If acknowledgement is lost, the only permissible
// follow-up on this connection is to look up the original operation on the
// same Agent. A rejected request never needs reconciliation.
func (a Application) Run(ctx context.Context, req control.Request, wait bool) (control.Operation, error) {
	raw, err := a.Invoke(ctx, req)
	var op control.Operation
	var remote *control.Error
	if errors.As(err, &remote) {
		return op, err
	}
	var uncertain uncertainRequest
	if err != nil && !errors.As(err, &uncertain) {
		return op, err
	}
	if err == nil {
		err = json.Unmarshal(raw, &op)
	}
	if err == nil && (!validOperation(op, req.ID, false) || op.Method != req.Method) {
		err = errors.New("操作回执与请求不匹配或状态无效")
	}
	if err != nil {
		op = control.Operation{ID: req.ID, Method: req.Method, State: "unknown"}
		if ctx.Err() != nil {
			return op, fmt.Errorf("操作 %s 结果待确认：%w", req.ID, err)
		}
	}
	if op.State == "unknown" || (wait && op.State == "running") {
		result, getErr := a.Get(ctx, req.ID, wait)
		if getErr != nil {
			return op, fmt.Errorf("操作 %s 结果待确认：%w", req.ID, getErr)
		}
		if result.ID != req.ID || result.Method != req.Method {
			return op, errors.New("操作查询结果与请求不匹配")
		}
		if op.State == "unknown" && req.Method == "scheduling.set" {
			// The earlier record might be for a conflicting reuse of the same ID.
			var strategy string
			if len(req.Params) > 0 {
				_ = json.Unmarshal(req.Params[0], &strategy)
			}
			if err := ConfirmSchedulingReceipt(result, strategy); err != nil {
				if err.Code == "conflict" {
					return control.Operation{}, err
				}
				return op, err
			}
		}
		op = result
	}
	if op.Error != nil {
		return op, op.Error
	}
	return op, nil
}

// LaunchSibling never searches PATH and never accepts a program name from
// a WebView or control.CLI argument.
func LaunchSibling(name string, args ...string) error {
	command, err := siblingCommand(name, args...)
	if err != nil {
		return err
	}
	if err := command.Start(); err != nil {
		return err
	}
	return command.Process.Release()
}

func siblingCommand(name string, args ...string) (*exec.Cmd, error) {
	if name != "hypomux.exe" && name != "hypomux-ui.exe" {
		return nil, errors.New("不支持的 HypoMux 程序")
	}
	if err := maintenance.Check(); err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(filepath.Dir(exe), name)
	if _, err := agentpeer.RoleForImage(filepath.Dir(exe), path); err != nil {
		return nil, err
	}
	command := exec.Command(path, args...)
	command.Dir = filepath.Dir(exe)
	return command, nil
}
