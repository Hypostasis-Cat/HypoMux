package flow

import (
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
)

func newModeBridge(t *testing.T, mode string, now time.Time) *bridge {
	t.Helper()
	b := &bridge{stats: Stats{Paths: make([]PathStats, 2)}, opts: Options{Selection: Adaptive, BondingMode: mode}}
	if err := b.opts.defaults(); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		l := &link{Path: &carrier.Path{Index: i}, lastEcho: now, data: make(chan transmission, 1)}
		l.estimate.start(time.Duration(50-40*i)*time.Millisecond, 0)
		b.paths[i] = l
	}
	return b
}

func TestExplicitModesRespectPolicy(t *testing.T) {
	now := time.Now()
	if (Options{BondingMode: "faster"}).Validate() == nil {
		t.Fatal("invalid mode")
	}
	b := newModeBridge(t, wire.ModeLatency, now)
	if b.opts.Chunk > 4096 || b.choose(-1, false) != b.paths[1] {
		t.Fatal("interactive traffic should prefer lower delay")
	}
	b = newModeBridge(t, wire.ModeSpeed, now)
	b.adapt.mask = 1
	b.paths[0].busy = true
	if b.choose(-1, false) != b.paths[1] {
		t.Fatal("speed mode allowed an old calibration to idle an available slot")
	}
	b = newModeBridge(t, wire.ModeFailover, now)
	if b.choose(-1, false) != b.paths[0] {
		t.Fatal("standby used while primary was healthy")
	}
	b.paths[0].busy = true
	if b.choose(-1, false) != nil {
		t.Fatal("busy primary leaked payload to standby")
	}
}

func TestFailoverQuarantinesOnlyStalePathsAndResumes(t *testing.T) {
	now := time.Now()
	b := newModeBridge(t, wire.ModeFailover, now)
	if err := b.tx.append([]byte("already read from application")); err != nil {
		t.Fatal(err)
	}
	b.schedule()
	original := <-b.paths[0].data
	tick := now.Add(400 * time.Millisecond)
	b.reviewLiveness(tick)
	if b.tx.pending() != nil {
		t.Fatal("quarantine without another live link")
	}
	b.paths[1].lastEcho = tick
	b.reviewLiveness(tick)
	b.schedule()
	if len(b.paths[1].data) != 1 || b.stats.Paths[1].Repaired != uint64(len(original.data)) {
		t.Fatal("lost range did not move to standby", b.stats)
	}
	retry := <-b.paths[1].data
	if original.at != retry.at || string(original.data) != string(retry.data) {
		t.Fatal("repair changed range")
	}
	b.paths[0].busy = false
	b.paths[0].lastEcho = tick
	b.reviewLiveness(tick)
	if b.choose(-1, false) != b.paths[0] {
		t.Fatal("primary did not recover")
	}
}

func TestRedundantCopyPromotedAfterPartialAck(t *testing.T) {
	b := newModeBridge(t, wire.ModeRedundant, time.Now())
	if err := b.tx.append([]byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	b.schedule()
	for i := range 2 {
		if len(b.paths[i].data) != 1 || b.stats.Paths[i].Assigned != 10 || b.stats.Paths[i].Repaired != 0 {
			t.Fatal("expected parallel copies", b.stats)
		}
	}
	if b.tx.next != 10 || b.tx.peak != 10 {
		t.Fatal("duplicate consumed window credit")
	}
	if err := b.tx.ack(wire.State{Committed: 4, Delivered: [4]uint64{0, 4}}); err != nil {
		t.Fatal(err)
	}
	h := b.tx.queue[0]
	b.tx.lost(1)
	if b.tx.pending() != nil || h.path != 0 {
		t.Fatal("surviving mirror was replayed")
	}
	b.tx.lost(0)
	if b.tx.pending() != h || h.at != 4 || string(h.data) != "456789" {
		t.Fatal("did not retain uncommitted suffix")
	}
}
