package mpbench

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
)

// TestMixedSessions checks a sustained flow and a series of short duplex
// connections against the same node, quotas and independent TCP observer.
// A normal run is a smoke test. Extend explicitly with
// HYPOMUX_MP_SOAK_MINUTES=30 and a suitably long go test timeout.
func TestMixedSessions(t *testing.T) {
	epochs, seconds := 1, 3
	if value := os.Getenv("HYPOMUX_MP_SOAK_MINUTES"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 60 {
			t.Fatal("HYPOMUX_MP_SOAK_MINUTES must be 1..60")
		}
		epochs, seconds = n, 60
	}
	count := seconds - 1
	bulk := Request{Up: uint64(seconds) * 125000, Down: uint64(seconds) * 125000}
	small := Request{Up: 2048, Down: 4096}
	perEpoch := bulk.Up + bulk.Down + uint64(count)*(small.Up+small.Down)
	node := newBatchNode(t, uint64(epochs)*perEpoch, flow.Options{
		Selection: flow.Earliest, ReadLimit: flow.NewLimit(5000), WriteLimit: flow.NewLimit(5000),
	})
	defer node.close(t)
	base := node.paths(2)
	base.Options = flow.Options{Selection: flow.Earliest, Chunk: 4096}
	initial := runtime.NumGoroutine()
	for epoch := range epochs {
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(seconds+18)*time.Second)
		long := base
		long.Options.ReadLimit = flow.NewLimit(1000)
		paths := [2]*Link{}
		for i := range 2 {
			paths[i] = &Link{UpKbps: 4000, DownKbps: 4000, RTT: 30 * time.Millisecond}
			long.Wrap[i] = paths[i].Wrapper()
		}
		bulkResult := make(chan response, 1)
		ready := make(chan struct{})
		go func() {
			r, e := Run(ctx, long, bulk, func() { close(ready) })
			bulkResult <- response{r, e}
		}()
		select {
		case <-ready:
		case failed := <-bulkResult:
			cancel()
			t.Fatal("long flow failed at setup", failed.err)
		case <-ctx.Done():
			cancel()
			t.Fatal(ctx.Err())
		}
		start := time.Now()
		cut := epoch % 2
		var mask uint32
		if seconds == 60 {
			mask = []uint32{Upstream | Downstream, Upstream, Downstream}[epoch%3]
		}
		batch := make([]Result, 0, seconds)
		var latencies []float64
		for i := range count {
			tick := start.Add(time.Duration(i)*time.Second + 500*time.Millisecond)
			select {
			case <-time.After(time.Until(tick)):
			case <-ctx.Done():
				cancel()
				t.Fatal(ctx.Err())
			}
			if i == 8 {
				paths[cut].Outage.Store(mask)
			}
			if i == 13 {
				paths[cut].Outage.Store(0)
			}
			began := time.Now()
			shortCtx, finish := context.WithTimeout(ctx, 5*time.Second)
			r, e := Run(shortCtx, base, small, nil)
			finish()
			if e != nil {
				cancel()
				t.Fatal("short flow", epoch, i, e)
			}
			batch = append(batch, r)
			latencies = append(latencies, time.Since(began).Seconds()*1000)
		}
		res := <-bulkResult
		cancel()
		if res.err != nil {
			t.Fatal("bulk flow", epoch, res.err)
		}
		b := res.r
		if mask != 0 && (paths[cut].Drops.Load() == 0 || b.Flow.Paths[cut].Generation < 2) {
			t.Fatal("incomplete fault/rejoin", epoch)
		}
		if len(b.Flow.Paths) != 2 {
			t.Fatal("expected two bulk paths")
		}
		node.check(t, append(batch, b), uint64((epoch+1)*seconds), uint64(epoch+1)*perEpoch)
		slices.Sort(latencies)
		runtime.GC()
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		sample := map[string]any{
			"epoch": epoch + 1, "seconds": time.Since(start).Seconds(), "accepts_total": node.target.Count(), "bytes_total": node.target.Reserved(),
			"goroutines": runtime.NumGoroutine(), "heap_bytes": mem.HeapAlloc,
			"short_count": count, "short_p50_ms": latencies[count/2], "short_p95_ms": latencies[int(math.Ceil(.95*float64(count)))-1],
			"fault_path": cut + 1, "fault_mask": mask, "bulk": b,
		}
		line, e := json.Marshal(sample)
		if e != nil {
			t.Fatal(e)
		}
		t.Logf("MIXED %s", line)
		if epoch >= 2 && runtime.NumGoroutine() > initial+80 {
			t.Fatal("tasks accumulated across epochs")
		}
	}
}
