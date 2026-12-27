package carrier

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/quic-go/quic-go"
)

func TestDatagramHandoffWhileGenerationRetires(t *testing.T) {
	now := time.Now()
	paths := DatagramPaths{BondingMode: wire.ModeFailover}
	for i := range 2 {
		paths.links[i] = &datagramLink{
			path: &Path{Index: i}, ctx: t.Context(), queue: make(chan datagram, 4),
			heartbeat: now, control: udpControl{sampled: now, start: now},
		}
	}
	old, standby := paths.links[0], paths.links[1]
	var cancel context.CancelFunc
	old.ctx, cancel = context.WithCancel(t.Context())
	cancel()
	head := datagram{data: []byte("unsent"), until: now.Add(time.Second)}
	paths.handoff(now, head)
	paths.handoff(now, datagram{data: []byte("expired"), until: now})
	paths.handoff(now, datagram{data: []byte("duplicate"), until: head.until, submitted: new(atomic.Bool)})
	if len(old.queue) != 0 || len(standby.queue) != 1 || standby.queued != len(head.data) {
		t.Fatal("stale or duplicate payload crossed the generation boundary")
	}
	if got := <-standby.queue; got.until != head.until || string(got.data) != string(head.data) {
		t.Fatal("deadline or data changed")
	}
}

func TestUDPBackpressureAndLostGauge(t *testing.T) {
	now := time.Unix(1000, 0)
	var healthy, busy udpControl
	s := quic.ConnectionStats{MinRTT: 30 * time.Millisecond, SmoothedRTT: 30 * time.Millisecond, CongestionWindow: 128 << 10, PacketsSent: 100, PacketsLost: 2}
	for _, c := range []*udpControl{&healthy, &busy} {
		c.observe(now, s, 0)
		c.demand = 16
	}
	s.PacketsSent += 100
	s.BytesSent += 100 << 10
	now = now.Add(100 * time.Millisecond)
	healthy.observe(now, s, 0)
	s.PacketsLost += 20
	s.SmoothedRTT = 120 * time.Millisecond
	s.CongestionWindow = 32 << 10
	busy.observe(now, s, 48)
	if busy.loss < .05 || busy.rate >= healthy.rate || busy.cost(now, 48<<10, 1024) < healthy.cost(now, 0, 1024)+20*time.Millisecond {
		t.Fatal(busy, healthy)
	}
	if busy.repair(now, 0) {
		t.Fatal("latency spike must suppress repair traffic")
	}
	before := busy.loss
	s.PacketsSent += 40
	s.PacketsLost = 1
	s.SmoothedRTT = s.MinRTT
	now = now.Add(50 * time.Millisecond)
	busy.observe(now, s, 0)
	if busy.loss >= before || !busy.repair(now, 0) || busy.repair(now, 8) {
		t.Fatal("late ACK or parity gating", busy)
	}
	busy.lastDrop = now
	if busy.repair(now, 0) {
		t.Fatal("local overload must disable repair")
	}
	now = now.Add(2 * time.Second)
	busy.observe(now, s, 0)
	if busy.loss != 0 || busy.repair(now, 0) {
		t.Fatal("stale loss carried through idle", busy)
	}
}

func TestUDPBoundedColdStartAndRotation(t *testing.T) {
	now := time.Unix(2000, 0)
	var c udpControl
	c.observe(now, quic.ConnectionStats{SmoothedRTT: 60 * time.Millisecond, CongestionWindow: 12000}, 0)
	if n, age := c.limits(now); n != maxUDPBytes || age != 350*time.Millisecond {
		t.Fatal(n, age)
	}
	for range 12 {
		if v := c.cost(now, 0, 1024); v != 0 {
			t.Fatal("initial traffic should rotate", v)
		}
		c.reserve(now, 1024)
	}
	c.blockedAt = now
	if c.cost(now.Add(30*time.Millisecond), 0, 1024) < 25*time.Millisecond {
		t.Fatal("stalled writer still selected")
	}
	if n, age := c.limits(now.Add(2 * time.Second)); n > maxUDPBytes || n < 65507 || age > 200*time.Millisecond {
		t.Fatal(n, age)
	}
	for range 2000 {
		c.reserve(now, 65507)
	}
	if c.finish.Sub(now) > 100*time.Millisecond {
		t.Fatal(c.finish)
	}
}

func TestUDPIdleWorkerTakesOnlyUnstartedDatagrams(t *testing.T) {
	now := time.Unix(1100, 0)
	var paths DatagramPaths
	for i := range 2 {
		paths.links[i] = &datagramLink{path: &Path{Index: i}, queue: make(chan datagram, 16)}
	}
	idle, slow := paths.links[0], paths.links[1]
	slow.control.blockedAt = now
	slow.queued = 3 // writer is already sending a separate packet
	for i := range 10 {
		slow.queue <- datagram{data: []byte{byte(i)}, until: now.Add(time.Second)}
		slow.queued++
	}
	paths.helpIdle(idle, now)
	if len(idle.queue) != 0 {
		t.Fatal("healthy worker lost ownership")
	}
	paths.helpIdle(idle, now.Add(10*time.Millisecond))
	if slow.queued != 12 || idle.queued != 1 || len(slow.queue) != 9 || len(idle.queue) != 1 {
		t.Fatal(slow.queued, idle.queued)
	}
	first := <-idle.queue
	if first.data[0] != 0 || !first.until.Equal(now.Add(time.Second)) || (<-slow.queue).data[0] != 1 {
		t.Fatal("duplicated or changed packet")
	}
}
