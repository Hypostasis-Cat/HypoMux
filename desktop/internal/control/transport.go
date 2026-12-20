package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"
)

type Handler interface {
	Handle(context.Context, Peer, Request) Response
}

// One independent call per connection lets a stop request overtake a pending
// long poll or approval. No network operation belongs to a client connection.
type Server struct {
	Listener net.Listener
	Handler  Handler
	Identify func(net.Conn) (Peer, error)
}

func (s Server) Serve(ctx context.Context) error {
	closeOnCancel := context.AfterFunc(ctx, func() { _ = s.Listener.Close() })
	defer closeOnCancel()
	defer s.Listener.Close()
	active := make(chan struct{}, 48)
	for {
		conn, err := s.Listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		select {
		case active <- struct{}{}:
			go func() {
				defer func() { <-active }()
				defer conn.Close()
				s.serve(ctx, conn)
			}()
		default:
			_ = conn.Close()
		}
	}
}

func (s Server) serve(ctx context.Context, conn net.Conn) {
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := conn.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return
	}
	peer, err := s.Identify(conn)
	if err != nil {
		return
	}
	var req Request
	if err := readMessage(conn, &req); err != nil {
		return
	}
	// The client never writes again. EOF cancels an unconfirmed action or
	// pending view, but a committed task runs under the Agent's own lifetime.
	call, cancel := context.WithCancel(ctx)
	defer cancel()
	_ = conn.SetReadDeadline(time.Time{})
	go func() { var b [1]byte; _, _ = conn.Read(b[:]); cancel() }()
	response := s.Handler.Handle(call, peer, req)
	if call.Err() != nil {
		return
	}
	_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	if err := writeMessage(conn, response); errors.Is(err, ErrTooLarge) {
		response.Result = nil
		response.Error = Failure("too_large", err.Error())
		_ = writeMessage(conn, response)
	}
}

type Client struct {
	Dial func(context.Context) (net.Conn, error)
}

func (c Client) Request(ctx context.Context, req Request) (Response, error) {
	if err := req.Validate(); err != nil {
		return Response{}, err
	}
	conn, err := c.Dial(ctx)
	if err != nil {
		return Response{}, fmt.Errorf("无法连接 HypoMux 后台：%w", err)
	}
	defer conn.Close()
	closeOnCancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer closeOnCancel()
	if until, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(until)
	}
	if err := writeMessage(conn, req); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := readMessage(conn, &resp); err != nil {
		if ctx.Err() != nil {
			return Response{}, ctx.Err()
		}
		return Response{}, fmt.Errorf("后台响应中断，操作结果待确认：%w", err)
	}
	if resp.Version != Version || resp.ID != req.ID || resp.AgentID == "" {
		return Response{}, errors.New("后台响应与请求不匹配")
	}
	if resp.Error != nil {
		return resp, resp.Error
	}
	if req.AgentID != "" && resp.AgentID != req.AgentID {
		return resp, Failure("stale", "后台已重启，请重新读取状态")
	}
	return resp, nil
}

func (c Client) Call(ctx context.Context, method string, dst any, args ...any) error {
	req, err := NewRequest(method, args...)
	if err != nil {
		return err
	}
	resp, err := c.Request(ctx, req)
	if err != nil || dst == nil {
		return err
	}
	return json.Unmarshal(resp.Result, dst)
}
