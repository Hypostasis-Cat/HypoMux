package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/controlapi"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/session"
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
	if err := ui.Call(ctx, "state.view", &first); err != nil || first.AgentID != hello.AgentID || len(first.History) != 1 {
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
		if got.err != nil || v.AgentID != hello.AgentID || v.Sequence != first.Sequence+1 || len(v.History) != 2 ||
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
	var delta observe.View
	if err := ui.Call(ctx, "state.wait", &delta, first.Sequence, first.AgentID); err != nil ||
		delta.HistoryKeep != 1 || len(delta.History) != 1 || delta.History[0].Links["device-1"] != 2048 {
		t.Fatal("incremental reader missed the new point", delta, err)
	}
	var replacement observe.View
	if err := ui.Call(ctx, "state.wait", &replacement, last.Sequence, "old-agent"); err != nil ||
		replacement.HistoryKeep != 0 || len(replacement.History) != 2 || replacement.AgentID != hello.AgentID {
		t.Fatal("identical sequence on a different Agent must return a full view immediately", replacement, err)
	}
	cli := localClient(t, a, control.CLI)
	var current status
	if err := cli.Call(ctx, "status", &current); err != nil || current.Sequence != last.Sequence || current.SessionBytes != sample.SessionBytes || !current.SampledAt.Equal(sample.SampledAt) {
		t.Fatal("CLI observed different counters", current, err)
	}
	watch := reqFor(a, "status.wait", first.Sequence)
	response, err := cli.Request(ctx, watch)
	var streamed status
	if err != nil || json.Unmarshal(response.Result, &streamed) != nil || !reflect.DeepEqual(streamed, current) {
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

func TestLongPollsLeaveRoomForCommandsAndReleaseCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &Agent{router: NewRouter(), operations: session.New(nil), quitSignal: make(chan struct{}),
			state: observe.New(observe.EngineSnapshot{Phase: "stopped"})}
		a.registerControl()
		start := reqFor(a, "network.start", "proxy")
		if _, err := a.operations.Submit(control.Desktop, start, func(ctx context.Context) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
		defer a.operations.Close(t.Context())
		desk := control.Peer{Role: control.Desktop}
		cases := []struct {
			peer  control.Peer
			req   control.Request
			limit int
		}{
			{desk, reqFor(a, "agent.wait"), 2},
			{desk, reqFor(a, "state.wait", a.State().Sequence), 16},
			{control.Peer{Role: control.CLI}, reqFor(a, "status.wait", a.State().Sequence), 16},
			{desk, reqFor(a, "operation.get", start.ID, true), 6},
		}
		for range 2 {
			ctx, cancel := context.WithCancel(t.Context())
			for _, tc := range cases {
				result := make(chan control.Response, tc.limit+1)
				for range tc.limit {
					go func() { result <- a.router.Handle(ctx, tc.peer, tc.req) }()
				}
				synctest.Wait()
				if len(result) != 0 {
					t.Errorf("%s rejected observers below limit", tc.req.Method)
				}
				if tc.req.Method == "status.wait" {
					// A separate budget would allow CLI readers to starve commands.
					other := a.router.Handle(ctx, tc.peer, reqFor(a, "traffic.wait", a.State().Sequence))
					if other.Error == nil || other.Error.Code != "busy" {
						t.Fatalf("traffic.wait did not share status.wait capacity: %v", other.Error)
					}
				}
				go func() { result <- a.router.Handle(ctx, tc.peer, tc.req) }()
				synctest.Wait()
				select {
				case resp := <-result:
					if resp.Error == nil || resp.Error.Code != "busy" {
						t.Errorf("%s excess observer got %v", tc.req.Method, resp.Error)
					}
				default:
					t.Errorf("%s occupied a command slot", tc.req.Method)
				}
			}
			for _, r := range []control.Request{reqFor(a, "agent.ping"), reqFor(a, "operation.get", start.ID, false)} {
				if out := a.router.Handle(ctx, desk, r); out.Error != nil {
					t.Error("observers prevented command", r.Method, out.Error)
				}
			}
			cancel()
			synctest.Wait()
		}
	})
}

func TestDesktopCannotSubmitOtherAgentPreflight(t *testing.T) {
	a := testAgent(t, nil)
	for _, args := range [][]any{{"tun"}, {"tun", "old-agent"}, {"proxy", "old-agent"}} {
		response := ask(a, control.Desktop, reqFor(a, "network.start", args...))
		if response.Error == nil || (args[0] == "tun" && response.Error.Code != "stale") || a.operations.Current().ID != "" {
			t.Fatalf("mismatched preflight reached the session or gave the wrong error: %+v", response)
		}
	}
}
