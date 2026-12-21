package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/controlapi"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

// Exercise framing, per-call connection teardown and the real router without
// publishing a test Agent on the user's control pipe.
type localListener struct {
	net.Listener
	pending chan net.Conn
	closed  chan struct{}
	once    sync.Once
}

func (l *localListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *localListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.pending:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *localListener) dial(ctx context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.pending <- server:
		return client, nil
	case <-l.closed:
	case <-ctx.Done():
	}
	client.Close()
	server.Close()
	return nil, net.ErrClosed
}

func localClient(t *testing.T, a *Agent, role control.Role) agentclient.Client {
	t.Helper()
	l := &localListener{pending: make(chan net.Conn), closed: make(chan struct{})}
	s := controlapi.Server{Listener: l, Handler: a, Identify: func(net.Conn) (control.Peer, error) { return control.Peer{Role: role}, nil }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return agentclient.Client{Dial: l.dial}
}

func TestReattachDesktopAndConcurrentReadersShareOneAgentView(t *testing.T) {
	a := testAgent(t, nil)
	// Drive the single producer ourselves so a read-triggered sample is visible.
	a.cancel()
	a.workers.Wait()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now().UTC().Truncate(time.Second)
	sample := observe.EngineSnapshot{Phase: "running", Mode: "proxy", CoreConnected: true,
		StartedAt: start, SampledAt: start.Add(time.Second), SessionBytes: 1024, DownloadBPS: 1024,
		Adapters: []observe.AdapterRuntime{{ID: "device-1", DownloadBPS: 1024}}}
	a.state.Publish(sample)
	ui := localClient(t, a, control.Desktop)
	app, hello, err := agentclient.Connect(ctx, ui)
	if err != nil || !slices.Contains(hello.Methods, "state.wait") {
		t.Fatal(hello, err)
	}
	var first observe.View
	if err := ui.Call(ctx, "state.view", &first); err != nil || len(first.History) != 1 {
		t.Fatal(first, err)
	}

	// Losing a UI during a long poll must not publish, stop or reset anything.
	abandoned, disconnect := context.WithCancel(ctx)
	firstCall := make(chan error, 1)
	connected := make(chan struct{})
	closingUI := agentclient.Client{Dial: func(c context.Context) (net.Conn, error) {
		conn, err := ui.Dial(c)
		close(connected)
		return conn, err
	}}
	go func() { firstCall <- closingUI.Call(abandoned, "state.wait", nil, first.Sequence) }()
	select {
	case <-connected:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	disconnect()
	if err := <-firstCall; err == nil {
		t.Fatal("disconnected poll completed successfully")
	}
	if a.State().Sequence != first.Sequence {
		t.Fatal("disconnect changed observation sequence")
	}

	const readers = 12
	type observation struct {
		view observe.View
		err  error
	}
	results := make(chan observation, readers)
	for range readers {
		go func() {
			var view observe.View
			err := ui.Call(ctx, "state.wait", &view, first.Sequence)
			results <- observation{view, err}
		}()
	}
	sample.SampledAt = sample.SampledAt.Add(time.Second)
	sample.SessionBytes += 2048
	sample.DownloadBPS = 2048
	sample.Adapters = []observe.AdapterRuntime{{ID: "device-1", DownloadBPS: 2048}}
	a.state.Publish(sample)
	for range readers {
		got := <-results
		v := got.view
		if got.err != nil || v.Sequence != first.Sequence+1 || len(v.History) != 2 ||
			v.History[0].Links["device-1"] != 1024 || v.History[1].Links["device-1"] != 2048 ||
			!v.Snapshot.StartedAt.Equal(start) || v.Snapshot.SessionBytes != sample.SessionBytes {
			t.Fatal("reader diverged from single producer", got.err, v)
		}
	}
	reopened, _, err := agentclient.Connect(ctx, ui)
	if err != nil || reopened.AgentID != app.AgentID {
		t.Fatal("reattach changed Agent", err)
	}
	req, _ := control.NewRequest("state.view")
	raw, err := reopened.Invoke(ctx, req)
	var last observe.View
	if err != nil || json.Unmarshal(raw, &last) != nil || len(last.History) != 2 || last.Sequence != first.Sequence+1 {
		t.Fatal("reattach lost sample history", err, last)
	}
	cli := localClient(t, a, control.CLI)
	var current status
	if err := cli.Call(ctx, "status", &current); err != nil || current.Sequence != last.Sequence || current.SessionBytes != sample.SessionBytes || !current.SampledAt.Equal(sample.SampledAt) {
		t.Fatal("CLI observed different counters", current, err)
	}
	watch := reqFor(a, "status.wait", first.Sequence)
	response, err := cli.Request(ctx, watch)
	var streamed status
	if err != nil || json.Unmarshal(response.Result, &streamed) != nil || streamed != current {
		t.Fatal("CLI subscription differed from the latest public view", streamed, err)
	}
	var wire map[string]any
	if json.Unmarshal(response.Result, &wire) != nil || wire["history"] != nil || wire["adapters"] != nil || wire["reason"] != nil {
		t.Fatal("subscription disclosed private details")
	}
	var denied *control.Error
	if err := cli.Call(ctx, "state.view", nil); !errors.As(err, &denied) || denied.Code != "forbidden" {
		t.Fatal("CLI could read private history", err)
	}
	reopened.AgentID = control.NewID()
	if _, err := reopened.Invoke(ctx, req); !errors.As(err, &denied) || denied.Code != "stale" {
		t.Fatal("stale client was accepted", err)
	}
	if a.State().Sequence != last.Sequence {
		t.Fatal("reads sampled the engine")
	}
}
