package mpbench

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func TestBenchmark(t *testing.T) {
	for name, r := range map[string]Request{"up": {Up: 512 << 10}, "down": {Down: 512 << 10}, "duplex": {Up: 512 << 10, Down: 512 << 10}} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cfg := LocalConfig{Links: []*Link{{UpKbps: 12000, DownKbps: 12000, RTT: 10 * time.Millisecond}, {UpKbps: 12000, DownKbps: 12000, RTT: 10 * time.Millisecond}}}
			result, err := Local(ctx, cfg, r)
			if err != nil {
				t.Fatal(err)
			}
			if result.Accept != 1 || result.Test == "" || result.Relay == nil || result.Relay.ID != result.Flow.ID {
				t.Fatal(result)
			}
			for _, p := range result.Flow.Paths {
				if r.Up > 0 && p.Delivered == 0 || r.Down > 0 && p.Received == 0 {
					t.Fatal("unused path", p)
				}
			}
		})
	}
}

func TestTargetBudgetBeforeReading(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	target, err := ListenTarget(1024)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	done := make(chan error, 1)
	go func() { done <- target.Serve(ctx) }()
	c, err := net.Dial("tcp4", target.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(time.Second))
	if err = binary.Write(c, order, header{Magic: magic, Down: 1025}); err != nil {
		t.Fatal(err)
	}
	if n, err := c.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		t.Fatal(n, err)
	}
	cancel()
	if err = <-done; err != nil || target.Reserved() != 0 {
		t.Fatal(target.Reserved(), err)
	}
}

func TestUnfinishedWindowFails(t *testing.T) {
	_, err := measure(sample{Elapsed: int64(time.Second), Measured: 50}, 50, header{Measure: int64(2 * time.Second)})
	if err == nil {
		t.Fatal("accepted short window")
	}
}
