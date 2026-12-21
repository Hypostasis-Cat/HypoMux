package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

func TestHandshakeChecksVersionAndInstanceBeforeBinding(t *testing.T) {
	for _, scenario := range []string{"valid", "wrong instance", "version", "frame limit", "missing hello", "unknown role"} {
		t.Run(scenario, func(t *testing.T) {
			hello := control.Hello{AgentID: "agent", MaxFrame: control.MaxFrame, Methods: []string{"hello", "status"}, Role: control.CLI}
			version := control.Version
			switch scenario {
			case "wrong instance":
				hello.AgentID = "old"
			case "version":
				version++
			case "frame limit":
				hello.MaxFrame--
			case "missing hello":
				hello.Methods = []string{"status"}
			case "unknown role":
				hello.Role = ""
			}
			server, conn := net.Pipe()
			defer server.Close()
			defer conn.Close()
			done := make(chan error, 1)
			go func() {
				defer server.Close()
				var req control.Request
				if err := control.ReadMessage(server, &req); err != nil {
					done <- err
					return
				}
				if req.Method != "hello" || req.AgentID != "" {
					done <- errors.New("expected unbound hello")
					return
				}
				result, _ := json.Marshal(hello)
				done <- control.WriteMessage(server, control.Response{
					ID: req.ID, Version: version, AgentID: "agent", Result: result,
				})
			}()
			client := Client{Dial: func(ctx context.Context) (net.Conn, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("unbounded handshake")
				}
				return conn, nil
			}}
			app, received, err := Connect(t.Context(), client)
			if replyErr := <-done; replyErr != nil {
				t.Fatal(replyErr)
			}
			if scenario == "valid" {
				if err != nil || app.AgentID != hello.AgentID || received.Role != hello.Role {
					t.Fatal(app.AgentID, received, err)
				}
				return
			}
			if err == nil || app.AgentID != "" || received.AgentID != "" {
				t.Fatal("bound to an incompatible Agent", app.AgentID, received, err)
			}
			if scenario == "version" || scenario == "frame limit" {
				var detail *control.Error
				if !errors.As(err, &detail) || detail.Code != "version" {
					t.Fatal(err)
				}
			}
		})
	}
}

type canceledDialConn struct {
	net.Conn
	writes int
}

func (c *canceledDialConn) Write([]byte) (int, error) {
	c.writes++
	return 0, net.ErrClosed
}

func TestCanceledCallCannotSubmitBeforeOrDuringDial(t *testing.T) {
	for _, cancelEarly := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		if cancelEarly {
			cancel()
		}
		server, pipe := net.Pipe()
		defer server.Close()
		defer pipe.Close()
		conn := &canceledDialConn{Conn: pipe}
		dials := 0
		c := Client{Dial: func(context.Context) (net.Conn, error) {
			dials++
			cancel()
			return conn, nil
		}}
		req, _ := control.NewRequest("network.start", "proxy")
		_, err := c.Request(ctx, req)
		cancel()
		if !errors.Is(err, context.Canceled) || conn.writes != 0 || (cancelEarly && dials != 0) {
			t.Fatalf("canceled request reached transport: early=%t dials=%d writes=%d error=%v", cancelEarly, dials, conn.writes, err)
		}
	}
}

func TestHandshakeHonorsCallerDeadline(t *testing.T) {
	server, conn := net.Pipe()
	defer server.Close()
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Millisecond)
	defer cancel()
	client := Client{Dial: func(c context.Context) (net.Conn, error) {
		parent, _ := ctx.Deadline()
		if deadline, ok := c.Deadline(); !ok || deadline.After(parent) {
			t.Fatal("overrode caller deadline")
		}
		return conn, nil
	}}
	app, _, err := Connect(ctx, client)
	if err == nil || app.AgentID != "" {
		t.Fatal("handshake succeeded without a server response")
	}
}
