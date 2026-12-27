package mpbench

import (
	"context"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// Both concurrent workloads use one independent TCP observer and a single
// two-session node. Keep a little extra space for reporting unexpected dials.
type batchNode struct {
	exit     remoteclient.Exit
	target   *Target
	accepted chan Acceptance
	relayed  chan ServerResult
	cancel   context.CancelFunc
	done     chan error
}

func newBatchNode(t *testing.T, budget uint64, options flow.Options) *batchNode {
	t.Helper()
	device, node, err := localPair()
	if err != nil {
		t.Fatal(err)
	}
	target, err := ListenTarget(budget)
	if err != nil {
		t.Fatal(err)
	}
	n := &batchNode{target: target, accepted: make(chan Acceptance, 68), relayed: make(chan ServerResult, 68), done: make(chan error, 2)}
	target.Record = func(a Acceptance) { n.accepted <- a }
	srv, err := relay.Listen(relay.Config{
		Listen: Loopback(), Identity: node, Service: Service, Target: target.Addr(),
		MaxSessions: 2, Lifetime: 2 * time.Minute, Options: options,
		Result: func(s flow.Stats, e error) { n.relayed <- ServerResult{s, e} },
	})
	if err != nil {
		target.Close()
		t.Fatal(err)
	}
	n.exit = remoteclient.Exit{Node: srv.Addr(), Identity: device, Service: Service}
	ctx, cancel := context.WithCancel(t.Context())
	n.cancel = cancel
	go func() { n.done <- target.Serve(ctx) }()
	go func() { n.done <- srv.Serve(ctx) }()
	return n
}

func (n *batchNode) paths(count int) remoteclient.Exit {
	e := n.exit
	for range count {
		e.Sources = append(e.Sources, carrier.Source{IP: Loopback().Addr()})
	}
	return e
}

func (n *batchNode) close(t *testing.T) {
	t.Helper()
	n.cancel()
	defer n.target.Close()
	timeout := time.After(5 * time.Second)
	for range 2 {
		select {
		case err := <-n.done:
			if err != nil {
				t.Error(err)
			}
		case <-timeout:
			t.Error("batch shutdown blocked")
			return
		}
	}
}

type response struct {
	r   Result
	err error
}

// Match by ID rather than assuming that completion order at the application,
// relay and TCP target is identical. Accept numbers and budgets are cumulative.
func (n *batchNode) check(t *testing.T, batch []Result, accepts, total uint64) {
	t.Helper()
	byTest, byID := map[string]Result{}, map[string]Result{}
	for _, r := range batch {
		byTest[r.Test], byID[r.Flow.ID] = r, r
	}
	if len(byTest) != len(batch) || len(byID) != len(batch) {
		t.Fatal("duplicate test or flow ID")
	}
	timeout := time.After(5 * time.Second)
	for len(byTest)+len(byID) > 0 {
		select {
		case a := <-n.accepted:
			r, ok := byTest[a.Test]
			var up, down uint64
			if r.Upload != nil {
				up = r.Upload.Bytes
			}
			if r.Download != nil {
				down = r.Download.Bytes
			}
			if !ok || !a.OK || a.Sequence != r.Accept || a.Down != down || a.Up != up {
				t.Fatal("independent target mismatch")
			}
			delete(byTest, a.Test)
		case v := <-n.relayed:
			s := v.Stats
			r, ok := byID[s.ID]
			if !ok || v.Err != nil || s.Sent != r.Flow.Received || s.Received != r.Flow.Sent || len(s.Paths) != len(r.Flow.Paths) {
				t.Fatal("independent relay mismatch", v.Err)
			}
			for i, p := range r.Flow.Paths {
				if s.Paths[i].Received != p.Delivered || s.Paths[i].Delivered != p.Received {
					t.Fatal("relay path mismatch")
				}
			}
			delete(byID, s.ID)
		case <-timeout:
			t.Fatal("missing observer record")
		}
	}
	if n.target.Count() != accepts || n.target.Reserved() != total {
		t.Fatal("unexpected target accept or byte count")
	}
}
