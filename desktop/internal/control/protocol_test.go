package control

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"strings"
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
