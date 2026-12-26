package flow

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

// The first path takes 512 ms to pace a full 16 KiB block. The other
// path has already delivered a later byte, exposing a real gap.
func pacedGap(t *testing.T) *bridge {
	t.Helper()
	b := &bridge{stats: Stats{Paths: make([]PathStats, 2)}}
	b.opts.Rate[0] = 256 * 125
	if err := b.opts.defaults(); err != nil {
		t.Fatal(err)
	}
	for i := range b.stats.Paths {
		b.paths[i] = &link{Path: &carrier.Path{Index: i, Generation: 1},
			pace: Limit{rate: b.opts.Rate[i]}, data: make(chan transmission, 1)}
	}
	for _, size := range []int{b.opts.Chunk, 1} {
		if err := b.tx.append(make([]byte, size)); err != nil {
			t.Fatal(err)
		}
	}
	b.schedule()
	<-b.paths[1].data
	if err := b.handle(event{kind: sent, from: b.paths[1]}); err != nil {
		t.Fatal(err)
	}
	if err := b.tx.ack(wire.State{GapEnd: uint64(b.opts.Chunk)}); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRepairWaitsForPacingButNotBlockedWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := pacedGap(t)
		block := <-b.paths[0].data
		if delay := time.Until(block.writeAt); delay != 512*time.Millisecond {
			t.Fatalf("unexpected pacing delay %v", delay)
		}
		time.Sleep(400 * time.Millisecond)
		b.schedule()
		if b.stats.Paths[1].Repaired != 0 {
			t.Fatal("repair while the worker was still pacing")
		}
		if !waitUntil(t.Context(), block.writeAt) {
			t.Fatal("pacing interrupted")
		}
		time.Sleep(290 * time.Millisecond)
		b.schedule()
		if b.stats.Paths[1].Repaired != 0 {
			t.Fatal("repair before the gap timeout")
		}
		// A partial acknowledgment trims the repair, without restarting its clock.
		if err := b.tx.ack(wire.State{Committed: 7, Delivered: [4]uint64{7}, GapEnd: uint64(b.opts.Chunk)}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Millisecond)
		b.schedule()
		if b.stats.Paths[1].Repaired != uint64(b.opts.Chunk-7) || (<-b.paths[1].data).at != 7 {
			t.Fatal("blocked write prevented repair of the outstanding suffix")
		}
	})
}

func TestPacingDoesNotDelayPathLossRepair(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := pacedGap(t)
		old := b.paths[0]
		b.paths[0] = nil
		b.tx.lost(0)
		b.schedule()
		if b.stats.Paths[1].Repaired != uint64(b.opts.Chunk) {
			t.Fatal("path loss must immediately reassign the pending block")
		}
		if err := b.handle(event{kind: sent, from: old}); err != nil || !b.paths[1].busy || b.tx.queue[0].path != 1 {
			t.Fatal("retired path affected an in-flight repair", err)
		}
	})
}
