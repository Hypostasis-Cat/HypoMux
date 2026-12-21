// Package agentclient connects desktop and automation clients to the
// local Agent. It never owns a listener or the Agent's lifecycle.
package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

type Client struct {
	Dial func(context.Context) (net.Conn, error)
}

var (
	ErrAgentAbsent = errors.New("HypoMux 后台未运行")
	ErrInterrupted = errors.New("后台通信中断")
)

// A write may have reached the Agent even if the acknowledgement was lost.
type uncertainRequest struct{ error }

func (e uncertainRequest) Unwrap() error { return e.error }

func (c Client) Request(ctx context.Context, req control.Request) (control.Response, error) {
	if err := ctx.Err(); err != nil {
		return control.Response{}, err
	}
	if err := req.Validate(); err != nil {
		return control.Response{}, err
	}
	conn, err := c.Dial(ctx)
	if err != nil {
		return control.Response{}, fmt.Errorf("无法连接 HypoMux 后台：%w", err)
	}
	defer conn.Close()
	closeOnCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer closeOnCancel()
	if until, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(until)
	}
	// A completed pipe dial can race with cancellation. Closing the socket
	// via AfterFunc alone does not prevent a first write from winning.
	if err := ctx.Err(); err != nil {
		return control.Response{}, err
	}
	if err := control.WriteMessage(conn, req); err != nil {
		return control.Response{}, uncertainRequest{fmt.Errorf("%w：%w", ErrInterrupted, err)}
	}
	var resp control.Response
	if err := control.ReadMessage(conn, &resp); err != nil {
		if ctx.Err() != nil {
			return control.Response{}, uncertainRequest{ctx.Err()}
		}
		return control.Response{}, uncertainRequest{fmt.Errorf("%w：%w", ErrInterrupted, err)}
	}
	if resp.ID != req.ID || resp.AgentID == "" || len(resp.AgentID) > 96 {
		return control.Response{}, uncertainRequest{errors.New("后台响应与请求不匹配")}
	}
	if resp.Version != control.Version {
		return control.Response{}, control.VersionError()
	}
	if req.AgentID != "" && resp.AgentID != req.AgentID {
		return control.Response{}, control.Failure("stale", "后台已重启，请重新读取状态")
	}
	if resp.Error != nil {
		return resp, resp.Error
	}
	return resp, nil
}

func (c Client) Call(ctx context.Context, method string, dst any, args ...any) error {
	req, err := control.NewRequest(method, args...)
	if err != nil {
		return err
	}
	resp, err := c.Request(ctx, req)
	if err != nil || dst == nil {
		return err
	}
	return json.Unmarshal(resp.Result, dst)
}
