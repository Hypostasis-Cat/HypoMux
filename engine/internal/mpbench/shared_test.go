package mpbench

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

// The foreground has the same one 40 Mbps, 30 ms path in all three
// cases. Only the presence and path count of a separate download change.
// This is a shared node payload budget, not a simulation of a physical
// upstream queue. Each short sample includes a fresh SOCKS + QUIC setup.
func TestSharedEgress(t *testing.T) {
	n := 1
	full := false
	if raw := os.Getenv("HYPOMUX_MP_SHARED_ROUNDS"); raw != "" {
		var err error
		n, err = strconv.Atoi(raw)
		if err != nil || n < 1 || n > 10 {
			t.Fatal("HYPOMUX_MP_SHARED_ROUNDS must be 1..10")
		}
		full = true
	}
	for round := range n {
		for pos := range 3 {
			// Rotate which condition comes first instead of always putting
			// the dual-path load after the idle control.
			background := (round + pos) % 3
			sharedTrial(t, round+1, background, full)
		}
	}
}

func sharedTrial(t *testing.T, round, background int, full bool) {
	t.Helper()
	samples, lead := 1, 100*time.Millisecond
	bulk := Request{Down: 4_000_000}
	if full {
		samples, lead = 30, time.Second
		bulk = Request{Down: 64_000_000, Warmup: time.Second, Measure: 14 * time.Second}
	}
	if background == 0 {
		bulk = Request{}
	}
	small := Request{Up: 2048, Down: 4096}
	total := uint64(samples)*(small.Up+small.Down) + bulk.Down
	node := newBatchNode(t, total, flow.Options{ReadLimit: flow.NewLimit(30000), Selection: flow.Earliest})
	defer node.close(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	makeExit := func(paths int) remoteclient.Exit {
		e := node.paths(paths)
		for i := range paths {
			e.Wrap[i] = (&Link{UpKbps: 40000, DownKbps: 40000, RTT: 30 * time.Millisecond}).Wrapper()
		}
		return e
	}
	ready, download := make(chan struct{}), make(chan response, 1)
	if background != 0 {
		go func() {
			r, err := Run(ctx, makeExit(background), bulk, func() { close(ready) })
			download <- response{r, err}
		}()
		select {
		case <-ready:
		case failed := <-download:
			t.Fatal("background startup", failed.err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	start := time.Now().Add(lead)
	var ms []float64
	batch := make([]Result, 0, samples+1)
	for i := range samples {
		select {
		case <-time.After(time.Until(start.Add(time.Duration(i) * 450 * time.Millisecond))):
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		exit := makeExit(1)
		began := time.Now()
		r, err := Run(ctx, exit, small, nil)
		ms = append(ms, time.Since(began).Seconds()*1000)
		if err != nil {
			t.Fatal("foreground transfer", err)
		}
		if len(download) != 0 {
			t.Fatal("background ended before the last short transfer")
		}
		batch = append(batch, r)
	}
	result := map[string]any{"round": round, "background_paths": background, "short_ms": ms, "node_kbps": 30000}
	expected := samples
	if background != 0 {
		var b response
		select {
		case b = <-download:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if b.err != nil {
			t.Fatal("background transfer", b.err)
		}
		r := b.r
		if len(r.Flow.Paths) != background || r.Download.Bytes != bulk.Down || r.Download.Mbps > 30.6 {
			t.Fatal("shared download accounting", r.Download)
		}
		for _, p := range r.Flow.Paths {
			if p.Received == 0 {
				t.Fatal("unused background path")
			}
		}
		result["bulk"] = r
		batch = append(batch, r)
		expected++
	}
	node.check(t, batch, uint64(expected), total)
	result["tcp_accepts"], result["reserved_bytes"] = node.target.Count(), node.target.Reserved()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("SHARED %s", data)
}
