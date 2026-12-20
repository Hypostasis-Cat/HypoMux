package engineclient

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type blockedWriter struct {
	closed chan struct{}
	once   sync.Once
}

func (writer *blockedWriter) Write([]byte) (int, error) {
	<-writer.closed
	return 0, errors.New("writer closed")
}

func (writer *blockedWriter) Close() error {
	writer.once.Do(func() { close(writer.closed) })
	return nil
}

type inertProcess struct{}

func (inertProcess) Wait() error { return nil }
func (inertProcess) Kill() error { return nil }
func (inertProcess) PID() int    { return 1 }

func TestReadLoopDeliversCoreEventsWithoutTreatingThemAsResponses(t *testing.T) {
	client := newClient(countingLauncher{}, countingLauncher{})
	session := &coreSession{
		reader: bytes.NewBufferString(
			"{\"protocol\":1,\"sequence\":7,\"event\":\"dns.fallback_required\",\"data\":{\"adapter\":\"WLAN\"}}\n",
		),
		close: func() error { return nil },
	}
	client.session = session
	go client.readLoop(session)

	select {
	case event := <-client.Events():
		if event.Name != "dns.fallback_required" || event.Sequence != 7 ||
			!bytes.Contains(event.Data, []byte(`"adapter":"WLAN"`)) {
			t.Fatalf("unexpected event: %#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("core event was not delivered")
	}
}

func TestRequestDeadlineInterruptsBlockedTransportWrite(t *testing.T) {
	client := newClient(countingLauncher{}, countingLauncher{})
	writer := &blockedWriter{closed: make(chan struct{})}
	client.session = &coreSession{
		writer:  writer,
		close:   writer.Close,
		process: inertProcess{},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	started := time.Now()
	err := client.Request(ctx, "engine.status", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked write did not return its context deadline: %v", err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("blocked write returned too late: %s", elapsed)
	}
}

func TestQueuedEventsRespectConnectionAndLogBudget(t *testing.T) {
	client := New()
	session := &coreSession{}
	client.session = session
	for i := 0; i < cap(client.logs); i++ {
		client.logs <- Event{origin: session, Name: "log.record"}
	}
	session.reader = bytes.NewBufferString("{\"event\":\"dns.fallback_required\"}\n")
	session.close = func() error { return nil }
	client.readLoop(session)
	select {
	case evt := <-client.Events():
		if client.Current(evt) {
			t.Fatal("dead session event still valid")
		}
		client.session = &coreSession{}
		if client.Current(evt) {
			t.Fatal("old recovery crossed session boundary")
		}
	default:
		t.Fatal("logs displaced a recovery event")
	}
	session.reader = bytes.NewBufferString("{\"event\":\"dns.fallback_required\"}\n")
	client.readLoop(session)
	if len(client.events) != 0 {
		t.Fatal("retired session published an event")
	}
}

func TestExpiredWriteCannotTearDownNewTransport(t *testing.T) {
	c := New()
	defer c.Close()
	previous := &coreSession{}
	replacement := &coreSession{process: inertProcess{}, close: func() error { return nil }}
	c.session = replacement
	c.hello = Hello{ProtocolVersion: 1}
	c.killSession(previous, context.Canceled)
	if c.Hello().ProtocolVersion != 1 {
		t.Fatal("new session killed by a late timeout")
	}
	select {
	case <-c.Disconnected():
		t.Fatal("stale disconnect signal")
	default:
	}
	c.Kill()
	select {
	case <-c.Disconnected():
	default:
		t.Fatal("lost core did not wake supervisor")
	}
}
