package flow

import (
	"sync"
	"testing"
	"time"
)

func TestMonitorAggregationAndRecovery(t *testing.T) {
	m := new(Monitor)
	now := time.Now()
	sample := func(state string) PathSample {
		t.Helper()
		p := m.Sample(0, 42, now)
		if p.State != state || p.IfIndex != 42 {
			t.Fatal("expected", state, p)
		}
		now = now.Add(time.Second)
		return p
	}
	sample("idle")
	opts := Options{Live: m}
	closeTCP := opts.BeginTCP(1)
	tcp, udp := opts.tracks[0], m.UDP(0)
	sample("connecting")
	tcp.Up()
	udp.Up()
	tcp.RTT(2 * time.Millisecond)
	udp.RTT(8 * time.Millisecond)
	tcp.Add(9, 16)
	udp.Add(10, 15)
	if got := sample("active"); got.TCP != 1 || got.UDP != 1 || got.RTTMS != 5 || got.UpBPS != 152 || got.DownBPS != 248 {
		t.Fatal(got)
	}
	opts.FailedTCP(0)
	if got := sample("degraded"); got.TCP != 0 || got.UDP != 1 || got.RTTMS != 8 || got.UpBPS+got.DownBPS != 0 {
		t.Fatal(got)
	}
	udp.Down()
	sample("offline")
	tcp.Up()
	udp.Up()
	sample("active")
	tcp.Add(10, 12)
	closeTCP()
	udp.Close()
	udp.Add(9999, 9999)
	if got := sample("idle"); got.UpBPS != 80 || got.DownBPS != 96 || got.TCP+got.UDP != 0 || got.RTTMS != 0 {
		t.Fatal(got)
	}
	short := m.UDP(1)
	short.Down()
	short.Close()
	now = time.Now()
	if got := m.Sample(1, 7, now); got.State != "offline" {
		t.Fatal("missed short failure", got)
	}
	if got := m.Sample(1, 7, now.Add(5*time.Second)); got.State != "idle" {
		t.Fatal("old failure persisted", got)
	}
}

func TestMonitorConcurrentConnections(t *testing.T) {
	m := new(Monitor)
	now := time.Now()
	m.Sample(0, 3, now)
	var workers sync.WaitGroup
	for range 32 {
		workers.Go(func() {
			u := m.UDP(0)
			defer u.Close()
			u.Up()
			for range 100 {
				u.Add(17, 18)
				u.RTT(time.Millisecond)
			}
		})
	}
	workers.Wait()
	p := m.Sample(0, 3, now.Add(2*time.Second))
	if p.State != "idle" || p.UpBPS != 32*100*17*4 || p.DownBPS != 32*100*18*4 {
		t.Fatal(p)
	}
}
