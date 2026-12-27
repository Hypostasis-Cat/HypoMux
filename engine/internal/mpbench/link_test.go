package mpbench

import (
	"errors"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestSharedLinkSerialization(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		shared := &SharedLink{Kbps: 800} // 100 bytes per millisecond
		socket := func() *linkSocket {
			return &linkSocket{
				link: &Link{SharedDown: shared, RTT: 10 * time.Millisecond},
				rx:   make(chan datagram, 1), tx: make(chan datagram, 1),
			}
		}
		a, b := socket(), socket()
		var nextA, nextB time.Time
		a.enqueue(a.rx, &nextA, 0, make([]byte, 1000), nil)
		a.enqueue(a.tx, &a.nextTX, 0, make([]byte, 2000), nil)
		b.enqueue(b.rx, &nextB, 0, make([]byte, 500), nil)
		// Uplink pays only its own propagation delay. Both downlinks
		// serialize on the same clock, then each pays half an RTT.
		for _, step := range []struct {
			s    *linkSocket
			q    chan datagram
			want time.Duration
		}{
			{a, a.tx, 5 * time.Millisecond},
			{a, a.rx, 15 * time.Millisecond},
			{b, b.rx, 20 * time.Millisecond},
		} {
			if d := step.s.dequeue(step.q); d.err != nil || time.Since(start) != step.want {
				t.Fatalf("delivery after %v, want %v: %v", time.Since(start), step.want, d.err)
			}
		}
		// An idle shared link cannot bank capacity. A separate NIC cap is
		// applied before the shared serialization and propagation delays.
		time.Sleep(time.Second)
		start = time.Now()
		b.enqueue(b.rx, &nextB, 400, make([]byte, 1000), nil)
		if d := b.dequeue(b.rx); d.err != nil || time.Since(start) != 35*time.Millisecond {
			t.Fatalf("unexpected stacked delay %v: %v", time.Since(start), d.err)
		}
	})
}

func TestSharedLinkConcurrentQueue(t *testing.T) {
	start := time.Unix(1, 0)
	for _, disabled := range []*SharedLink{nil, {}} {
		if at, ok := disabled.reserve(start, 1000); !ok || !at.Equal(start) {
			t.Fatal("disabled link shifted a packet")
		}
	}
	shared := &SharedLink{Kbps: 800}
	// At t=0, the last allowed packet starts at exactly 180 ms.
	var wg sync.WaitGroup
	slots := make(chan time.Duration, 32)
	for range cap(slots) {
		wg.Go(func() {
			if at, ok := shared.reserve(start, 1000); ok {
				slots <- at.Sub(start)
			}
		})
	}
	wg.Wait()
	close(slots)
	seen := map[time.Duration]bool{}
	for slot := range slots {
		if seen[slot] {
			t.Fatal("overlapping reservations", slot)
		}
		seen[slot] = true
	}
	if len(seen) != 19 {
		t.Fatal("queue limit", len(seen))
	}
	for i := 1; i <= 19; i++ {
		if !seen[time.Duration(i)*10*time.Millisecond] {
			t.Fatal("missing slot", i)
		}
	}
	if at, ok := shared.reserve(start.Add(10*time.Millisecond), 1000); !ok || at.Sub(start) != 200*time.Millisecond {
		t.Fatal("rejected packets consumed queue capacity", at.Sub(start), ok)
	}
}

func loopbackUDP(t *testing.T) *net.UDPConn {
	t.Helper()
	c, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(Loopback()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestLinkCloseDeliversQueuedDatagrams(t *testing.T) {
	receiver := loopbackUDP(t)
	link := &Link{RTT: 50 * time.Millisecond}
	sender := link.Wrapper()(loopbackUDP(t))
	defer sender.Close()
	for i := range 3 {
		if _, err := sender.WriteTo([]byte{byte(i)}, receiver.LocalAddr()); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { _ = sender.Close() })
	}
	wg.Wait()
	if _, err := sender.WriteTo([]byte{4}, receiver.LocalAddr()); !errors.Is(err, net.ErrClosed) {
		t.Fatal("write after close", err)
	}
	if err := receiver.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 8)
	for i := range 3 {
		if n, _, err := receiver.ReadFrom(buf); err != nil || n != 1 || buf[0] != byte(i) {
			t.Fatal("lost or reordered a previously accepted datagram on close", i, n, err)
		}
	}
	if link.Drops.Load() != 0 {
		t.Fatal("unexpected drops")
	}
}

func TestLinkCloseBounded(t *testing.T) {
	receiver := loopbackUDP(t)
	link := &Link{UpKbps: 1}
	sender := link.Wrapper()(loopbackUDP(t))
	// The requested serialization delay exceeds 8 s. Cancellation must
	// not wait for that delay, and no packet may jump ahead of its slot.
	if _, err := sender.WriteTo(make([]byte, 1024), receiver.LocalAddr()); err != nil {
		t.Fatal(err)
	}
	finished := make(chan struct{})
	go func() { _ = sender.Close(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("emulation teardown stalled")
	}
	if err := receiver.SetReadDeadline(time.Now().Add(25 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := receiver.ReadFrom(make([]byte, 1024)); err == nil {
		t.Fatal("close bypassed serialization")
	}
}
