package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// A short-lived client pins the Agent instance during a mutation. In
// particular, a retry cannot turn into a new start after an Agent restart.
type Application struct {
	Client  Client
	AgentID string
}

type Operation struct {
	ID       string          `json:"id"`
	Method   string          `json:"method"`
	State    string          `json:"state"`
	Started  time.Time       `json:"started_at"`
	Finished *time.Time      `json:"finished_at,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	Error    *Error          `json:"error,omitempty"`
}

func Connect(ctx context.Context, client Client) (Application, Hello, error) {
	var hello Hello
	if err := client.Call(ctx, "hello", &hello); err != nil {
		return Application{}, hello, err
	}
	if hello.AgentID == "" {
		return Application{}, hello, errors.New("无效的后台实例")
	}
	return Application{Client: client, AgentID: hello.AgentID}, hello, nil
}

func (a Application) Invoke(ctx context.Context, r Request) (json.RawMessage, error) {
	r.AgentID = a.AgentID
	resp, err := a.Client.Request(ctx, r)
	return resp.Result, err
}

func (a Application) Get(ctx context.Context, id string, wait bool) (Operation, error) {
	req, err := NewRequest("operation.get", id, wait)
	if err != nil {
		return Operation{}, err
	}
	raw, err := a.Invoke(ctx, req)
	var op Operation
	if err == nil {
		err = json.Unmarshal(raw, &op)
	}
	return op, err
}

// Run submits once. If acknowledgement is lost, the only permissible
// follow-up on this connection is to look up the original operation on the
// same Agent. A rejected request never needs reconciliation.
func (a Application) Run(ctx context.Context, req Request, wait bool) (Operation, error) {
	raw, err := a.Invoke(ctx, req)
	var op Operation
	var remote *Error
	if errors.As(err, &remote) {
		return op, err
	}
	if err == nil {
		err = json.Unmarshal(raw, &op)
	}
	if err != nil {
		op = Operation{ID: req.ID, Method: req.Method, State: "unknown"}
		if ctx.Err() != nil {
			return op, fmt.Errorf("操作 %s 结果待确认：%w", req.ID, err)
		}
	}
	if op.ID != req.ID || op.Method != req.Method {
		return Operation{}, errors.New("操作回执与请求不匹配")
	}
	if op.State == "unknown" || (wait && op.State == "running") {
		result, getErr := a.Get(ctx, req.ID, wait)
		if getErr != nil {
			return op, fmt.Errorf("操作 %s 结果待确认：%w", req.ID, getErr)
		}
		if result.ID != req.ID || result.Method != req.Method {
			return op, errors.New("操作查询结果与请求不匹配")
		}
		op = result
	}
	if op.Error != nil {
		return op, op.Error
	}
	return op, nil
}

// LaunchSibling never searches PATH and never accepts a program name from
// a WebView or CLI argument.
func LaunchSibling(name string, args ...string) error {
	if name != "hypomux.exe" && name != "hypomux-ui.exe" {
		return errors.New("不支持的 HypoMux 程序")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path := filepath.Join(filepath.Dir(exe), name)
	if _, err := roleForImage(filepath.Dir(exe), path); err != nil {
		return err
	}
	command := exec.Command(path, args...)
	command.Dir = filepath.Dir(exe)
	if err := command.Start(); err != nil {
		return err
	}
	return command.Process.Release()
}
