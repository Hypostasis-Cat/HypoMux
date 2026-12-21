// Package controlapi serves one authenticated local Agent call per connection.
package controlapi

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

type Handler interface {
	Handle(context.Context, control.Peer, control.Request) control.Response
}

// One independent call per connection lets a stop request overtake a pending
// long poll or approval. No network operation belongs to a client connection.
type Server struct {
	Listener net.Listener
	Handler  Handler
	Identify func(net.Conn) (control.Peer, error)
}

func (s Server) Serve(ctx context.Context) error {
	closeOnCancel := context.AfterFunc(ctx, func() { _ = s.Listener.Close() })
	defer closeOnCancel()
	defer s.Listener.Close()
	active := make(chan struct{}, 48)
	var calls sync.WaitGroup
	for {
		conn, err := s.Listener.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				// A graceful listener close gives agent.wait a chance to send
				// the quit signal before the host cancels the transports.
				if ctx.Err() == nil {
					calls.Wait()
				}
				return nil
			}
			return err
		}
		select {
		case active <- struct{}{}:
			calls.Add(1)
			go func() {
				defer calls.Done()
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
	var req control.Request
	if err := control.ReadMessage(conn, &req); err != nil {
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
	if err := control.WriteMessage(conn, response); errors.Is(err, control.ErrTooLarge) {
		response.Result = nil
		response.Error = control.Failure("too_large", err.Error())
		_ = control.WriteMessage(conn, response)
	}
}
