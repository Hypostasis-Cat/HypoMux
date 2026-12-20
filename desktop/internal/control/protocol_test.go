package control

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFraming(t *testing.T) {
	for _, n := range []int{8, MaxFrame - 1, MaxFrame + 1, MaxFrame * 3} {
		r, _ := NewRequest("import", strings.Repeat("x", n))
		var wire bytes.Buffer
		if err := writeMessage(&wire, r); err != nil {
			t.Fatal(err)
		}
		var got Request
		if err := readMessage(&wire, &got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Params[0], r.Params[0]) || got.ID != r.ID || wire.Len() != 0 {
			t.Fatal("message corruption")
		}
	}
	for _, n := range []uint32{0, MaxFrame + 1, ^uint32(0)} {
		buf := bytes.NewReader(binary.LittleEndian.AppendUint32(nil, n))
		if err := readMessage(buf, &Request{}); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("length %d: %v", n, err)
		}
	}
}

type handlerFunc func(context.Context, Peer, Request) Response

func (f handlerFunc) Handle(c context.Context, p Peer, r Request) Response { return f(c, p, r) }
func testClient(t *testing.T, h handlerFunc) Client {
	t.Helper()
	return Client{Dial: func(ctx context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		s := Server{Identify: func(net.Conn) (Peer, error) { return Peer{Role: CLI}, nil }, Handler: h}
		go func() { defer a.Close(); s.serve(context.Background(), a) }()
		return b, nil
	}}
}
func TestCallAndCheckResponseIdentity(t *testing.T) {
	client := testClient(t, func(_ context.Context, p Peer, r Request) Response {
		if p.Role != CLI {
			t.Errorf("untrusted role %v", p)
		}
		return Response{ID: r.ID, AgentID: "new", Version: Version, Result: json.RawMessage(`{"phase":"running"}`)}
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var result map[string]string
	if err := client.Call(ctx, "state.get", &result); err != nil || result["phase"] != "running" {
		t.Fatal(err, result)
	}
	r, _ := NewRequest("state.get")
	r.AgentID = "old"
	if _, err := client.Request(ctx, r); err == nil {
		t.Fatal("accepted a different agent")
	}
}
func TestDisconnectCancelsPendingApproval(t *testing.T) {
	done := make(chan struct{})
	entered := make(chan struct{})
	client := testClient(t, func(ctx context.Context, _ Peer, _ Request) Response {
		close(entered)
		<-ctx.Done()
		close(done)
		return Response{}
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
	req, _ := NewRequest("network.start")
	var writes, reads atomic.Int32
	app := Application{AgentID: "agent", Client: testClient(t, func(_ context.Context, _ Peer, r Request) Response {
		if r.AgentID != "agent" {
			t.Errorf("unbound %s", r.Method)
		}
		response := Response{ID: r.ID, AgentID: "agent", Version: Version}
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
			response.Result, _ = json.Marshal(Operation{ID: req.ID, Method: req.Method, State: "succeeded"})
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
	app := Application{AgentID: "agent", Client: testClient(t, func(_ context.Context, _ Peer, r Request) Response {
		requests.Add(1)
		return Response{ID: r.ID, AgentID: "agent", Version: Version, Error: Failure("denied", "rejected")}
	})}
	req, _ := NewRequest("network.stop")
	_, err := app.Run(t.Context(), req, true)
	var remote *Error
	if !errors.As(err, &remote) || remote.Code != "denied" || requests.Load() != 1 {
		t.Fatal(err, requests.Load())
	}
}
