package controlapi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

type handlerFunc func(context.Context, control.Peer, control.Request) control.Response

func (f handlerFunc) Handle(c context.Context, p control.Peer, r control.Request) control.Response {
	return f(c, p, r)
}

type quitListener struct {
	net.Listener
	connection chan net.Conn
	closed     chan struct{}
}

func (l *quitListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.connection:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *quitListener) Close() error {
	select {
	case <-l.closed:
	default:
		close(l.closed)
	}
	return nil
}

func TestGracefulListenerCloseDeliversPendingQuitReply(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	listener := &quitListener{connection: make(chan net.Conn, 1), closed: make(chan struct{})}
	client, peer := net.Pipe()
	defer client.Close()
	listener.connection <- peer
	server := Server{
		Listener: listener,
		Identify: func(net.Conn) (control.Peer, error) { return control.Peer{Role: control.Desktop}, nil },
		Handler: handlerFunc(func(_ context.Context, _ control.Peer, r control.Request) control.Response {
			_ = listener.Close()
			return control.Response{ID: r.ID, AgentID: "agent", Version: control.Version, Result: json.RawMessage("true")}
		}),
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx); cancel() }()
	c := agentclient.Client{Dial: func(context.Context) (net.Conn, error) { return client, nil }}
	var confirmed bool
	if err := c.Call(ctx, "agent.wait", &confirmed); err != nil || !confirmed {
		t.Fatalf("failed to receive exit confirmation: %v, %v", confirmed, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func testClient(t *testing.T, h handlerFunc) agentclient.Client {
	t.Helper()
	return agentclient.Client{Dial: func(ctx context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		s := Server{Identify: func(net.Conn) (control.Peer, error) { return control.Peer{Role: control.CLI}, nil }, Handler: h}
		go func() { defer a.Close(); s.serve(context.Background(), a) }()
		return b, nil
	}}
}
func TestCallAndCheckResponseIdentity(t *testing.T) {
	client := testClient(t, func(_ context.Context, p control.Peer, r control.Request) control.Response {
		if p.Role != control.CLI {
			t.Errorf("untrusted role %v", p)
		}
		return control.Response{ID: r.ID, AgentID: "new", Version: control.Version, Result: json.RawMessage(`{"phase":"running"}`)}
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var result map[string]string
	if err := client.Call(ctx, "state.get", &result); err != nil || result["phase"] != "running" {
		t.Fatal(err, result)
	}
	r, _ := control.NewRequest("state.get")
	r.AgentID = "old"
	if _, err := client.Request(ctx, r); err == nil {
		t.Fatal("accepted a different agent")
	}
}
func TestReplacementAgentCannotReturnOldResultOrClosingSignal(t *testing.T) {
	for _, failed := range []bool{false, true} {
		app := agentclient.Application{AgentID: "old", Client: testClient(t, func(_ context.Context, _ control.Peer, r control.Request) control.Response {
			resp := control.Response{Version: control.Version, ID: r.ID, AgentID: "new"}
			if failed {
				resp.Error = control.Failure("closing", "other instance")
			} else {
				resp.Result = json.RawMessage("true")
			}
			return resp
		})}
		r, _ := control.NewRequest("agent.wait")
		out, err := app.Invoke(t.Context(), r)
		var detail *control.Error
		if !errors.As(err, &detail) || detail.Code != "stale" || len(out) != 0 {
			t.Errorf("replacement instance leaked a response %q %v", out, err)
		}
	}
}

func TestOperationQueryNeedsMatchingIdentityAndOutcome(t *testing.T) {
	now := time.Now()
	for _, result := range []control.Operation{
		{ID: "mine", Method: "network.stop", State: "succeeded", Started: now, Finished: &now},
		{ID: "mine", Method: "network.stop", State: "succeeded", Started: now, Result: json.RawMessage(`{"phase":"stopped"}`)},
		{ID: "mine", Method: "network.stop", State: "succeeded", Started: now, Finished: &now, Result: json.RawMessage("null")},
		{ID: "other", Method: "network.stop", State: "succeeded"},
		{ID: "mine", Method: "network.stop", State: "failed"},
		{ID: "mine", Method: "network.stop", State: "running"},
		{ID: "mine", Method: "network.stop", State: "unknown"},
		{ID: "mine", Method: "network.stop", State: "succeeded", Error: control.Failure("execution", "failed")},
	} {
		app := agentclient.Application{AgentID: "agent", Client: testClient(t, func(_ context.Context, _ control.Peer, r control.Request) control.Response {
			raw, _ := json.Marshal(result)
			return control.Response{ID: r.ID, AgentID: "agent", Version: control.Version, Result: raw}
		})}
		if _, err := app.Get(t.Context(), "mine", true); err == nil {
			t.Errorf("accepted invalid terminal result %+v", result)
		}
	}
}

func TestDisconnectCancelsPendingApproval(t *testing.T) {
	done := make(chan struct{})
	entered := make(chan struct{})
	client := testClient(t, func(ctx context.Context, _ control.Peer, _ control.Request) control.Response {
		close(entered)
		<-ctx.Done()
		close(done)
		return control.Response{}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.Call(ctx, "network.start", nil)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("no request")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("approval survived disconnect")
	}
}

func TestLostAcknowledgementLooksUpTheOriginalCommandOnce(t *testing.T) {
	req, _ := control.NewRequest("network.start")
	var writes, reads atomic.Int32
	app := agentclient.Application{AgentID: "agent", Client: testClient(t, func(_ context.Context, _ control.Peer, r control.Request) control.Response {
		if r.AgentID != "agent" {
			t.Errorf("unbound %s", r.Method)
		}
		response := control.Response{ID: r.ID, AgentID: "agent", Version: control.Version}
		switch r.Method {
		case "network.start":
			writes.Add(1)
			// Simulate an interrupted acknowledgement.
			response.ID = "incomplete"
		case "operation.get":
			reads.Add(1)
			if len(r.Params) != 2 || string(r.Params[0]) != `"`+req.ID+`"` || string(r.Params[1]) != "true" {
				t.Errorf("incorrect recovery %s", r.Params)
			}
			now := time.Now()
			response.Result, _ = json.Marshal(control.Operation{ID: req.ID, Method: req.Method, State: "succeeded",
				Started: now, Finished: &now, Result: json.RawMessage(`{"phase":"running"}`)})
		default:
			t.Errorf("unexpected %s", r.Method)
		}
		return response
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	result, err := app.Run(ctx, req, true)
	if err != nil || result.State != "succeeded" || writes.Load() != 1 || reads.Load() != 1 {
		t.Fatal(result, err, writes.Load(), reads.Load())
	}
}

func TestDeniedCommandIsNeverQueriedOrReplayed(t *testing.T) {
	var requests atomic.Int32
	app := agentclient.Application{AgentID: "agent", Client: testClient(t, func(_ context.Context, _ control.Peer, r control.Request) control.Response {
		requests.Add(1)
		return control.Response{ID: r.ID, AgentID: "agent", Version: control.Version, Error: control.Failure("denied", "rejected")}
	})}
	req, _ := control.NewRequest("network.stop")
	_, err := app.Run(t.Context(), req, true)
	var remote *control.Error
	if !errors.As(err, &remote) || remote.Code != "denied" || requests.Load() != 1 {
		t.Fatal(err, requests.Load())
	}
}
