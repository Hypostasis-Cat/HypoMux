package proxy

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/diagnostic"
)

func TestIdleBackupProbeBudget(t *testing.T) {
	_, links, now := latencyFixture()
	server, err := New(Config{Adapters: links, Strategy: StrategyLatency, Local: LocalPolicy{Links: map[string]LinkRule{
		"b": {Role: "backup", Daily: 1},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	s := server.scheduler
	p := s.latency
	*now = time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, now.Location())
	p.now = func() time.Time { return *now }
	s.health.now = p.now
	var a, b atomic.Int64
	var primaryDown bool
	p.probe = func(_ context.Context, c diagnostic.Config) diagnostic.Result {
		if c.SourceIP == links[1].SourceIP {
			b.Add(1)
		} else {
			a.Add(1)
			if primaryDown {
				return diagnostic.Result{Sent: 1}
			}
		}
		return diagnostic.Result{Sent: 1, Received: 1, AvgLatencyMS: 11}
	}
	tick := func() int64 {
		old := b.Load()
		p.round(context.Background(), s)
		*now = now.Add(time.Second)
		return b.Load() - old
	}
	for range 300 {
		tick()
	}
	t.Logf("idle 300s: primary=%d standby=%d", a.Load(), b.Load())
	if a.Load() != 600 || b.Load() > 128 || b.Load() < 120 {
		t.Errorf("unexpected reference counts: %d %d", a.Load(), b.Load())
	}
	primaryDown = true
	tick()
	if tick() != 2 || tick() != 2 {
		t.Error("standby didn't wake on first missed reference")
	}
	if !p.failedAgainst(links[0], links[1], "192.0.2.50") {
		t.Error("three paired losses must still permit existing UDP failover")
	}
	primaryDown = false
	p.watch("192.0.2.75")
	if tick() != 3 || tick() != 3 {
		t.Error("active target not measured on standby")
	}
	server.registry.adapters["b"].bytesDown.Store(1 << 20)
	if n := tick(); n != 0 {
		t.Errorf("exhausted link received %d probes", n)
	}
	if values, _ := p.snapshot(links[1:]); len(values) != 0 {
		t.Error("kept measurements after quota closed")
	}
	*now = now.AddDate(0, 0, 1)
	if tick() != 2 {
		t.Fatal("standby did not restart after daily quota reset")
	}
	if values, _ := p.snapshot(links[1:]); len(values) != 2 || values[0].Samples != 1 || values[1].Samples != 1 {
		t.Fatal("quota reset reused stale samples")
	}
}

func TestBackupProbeFamilyAndActivity(t *testing.T) {
	p, links, now := latencyFixture()
	links[1].SourceIPv6 = "2001:db8::2"
	s := newScheduler(links, false)
	s.setStrategy(StrategyLatency)
	s.health.now = p.now
	backup := &adapterCounters{}
	s.links = map[string]*policyLink{"b": {rule: LinkRule{Role: "backup"}, counters: backup}}
	var v4, v6 atomic.Int64
	p.probe = func(_ context.Context, c diagnostic.Config) diagnostic.Result {
		switch c.SourceIP {
		case links[1].SourceIP:
			v4.Add(1)
		case links[1].SourceIPv6:
			v6.Add(1)
		}
		return diagnostic.Result{Sent: 1, Received: 1, AvgLatencyMS: 15}
	}
	check := func(want4, want6 int64) {
		t.Helper()
		p.round(context.Background(), s)
		if n, m := v4.Swap(0), v6.Swap(0); n != want4 || m != want6 {
			t.Fatalf("standby probes v4=%d v6=%d, want %d and %d", n, m, want4, want6)
		}
		*now = now.Add(time.Second)
	}
	for range 3 {
		check(2, 2)
	}
	check(0, 2) // Only the standby serves IPv6.
	backup.active.Store(1)
	check(2, 2)
	backup.active.Store(0)
	check(0, 2)
	s.health.recordFamily(links[0], "tcp4", false)
	check(2, 2)
	s.health.recordFamily(links[0], "tcp4", true)
	check(0, 2)
	s.health.recordComparativeTimeout("a", "x")
	check(2, 2)
	s.health.recordSuccess("a", "")
	check(0, 2)
	links[0].SourceIPv6 = "2001:db8::1"
	s.update(SchedulingConfig{Strategy: StrategyLatency, Adapters: links})
	for range 3 {
		check(2, 2)
	} // Rebinding requires new samples in both families.
	check(0, 0)
	s.health.recordFamily(links[0], "tcp6", false)
	check(0, 2)
	s.update(SchedulingConfig{Strategy: StrategyLatency, Adapters: links[1:]})
	check(2, 2)
	s.update(SchedulingConfig{Strategy: StrategyElastic, Adapters: links})
	check(0, 0)
}
