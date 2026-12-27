package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/carrier"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/flow"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/wire"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

func TestLimitedServer(t *testing.T) {
	for _, chunk := range []string{"default", "1024", strconv.Itoa(wire.MaxData)} {
		t.Run(chunk, func(t *testing.T) { exerciseLimitedServer(t, chunk, 0) })
	}
}

func TestServerUDPSendBudget(t *testing.T) {
	t.Run("transfer", func(t *testing.T) { exerciseLimitedServer(t, "default", 100000) })
	t.Run("handshake exceeds budget", func(t *testing.T) { exerciseLimitedServer(t, "default", 1) })
}

func TestServerRejectsBadChunkBeforePairing(t *testing.T) {
	for _, mode := range []string{"serve", "forward"} {
		for _, size := range []int{-1, 0, wire.MaxData + 1} {
			err := run(t.Context(), []string{mode, "-chunk", strconv.Itoa(size)}, io.Discard)
			if err == nil || !strings.Contains(err.Error(), "invalid server chunk size") {
				t.Fatalf("%s chunk %d: %v", mode, size, err)
			}
		}
	}
}

func exerciseLimitedServer(t *testing.T, chunk string, udpBudget int) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	dir := t.TempDir()
	dev, node := filepath.Join(dir, "dev"), filepath.Join(dir, "node")
	if _, err := identity.Generate(dev, false); err != nil {
		t.Fatal(err)
	}
	if err := run(ctx, []string{"init", "-identity", node}, io.Discard); err != nil {
		t.Fatal(err)
	}
	device, err := identity.Load(dev, filepath.Join(node, identity.Certificate), false)
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan []byte, 10)
	done := make(chan error, 1)
	args := []string{"serve", "-listen", "127.0.0.1:0", "-identity", node, "-peer", filepath.Join(dev, identity.Certificate), "-lifetime", "10s", "-budget", "40000"}
	if chunk != "default" {
		args = append(args, "-chunk", chunk)
	}
	if udpBudget > 0 {
		args = append(args, "-udp-send-budget", strconv.Itoa(udpBudget))
	}
	go func() { done <- run(ctx, args, sink(ready)) }()
	next := func() []byte {
		select {
		case p := <-ready:
			return p
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case err := <-done:
			t.Fatal("node stopped early", err)
		}
		return nil
	}
	var ev struct {
		Data struct {
			Port      uint16 `json:"udp_port"`
			UDPBudget int    `json:"udp_send_budget"`
			Chunk     int    `json:"chunk_bytes"`
			NodeUp    int64  `json:"node_up_kbps"`
			NodeDown  int64  `json:"node_down_kbps"`
			Path      int64  `json:"path_kbps"`
		} `json:"data"`
	}
	if err = json.Unmarshal(next(), &ev); err != nil || ev.Data.Port == 0 || ev.Data.UDPBudget != udpBudget {
		t.Fatal("readiness", err)
	}
	if chunk == "default" {
		chunk = "16384"
	}
	if strconv.Itoa(ev.Data.Chunk) != chunk || ev.Data.NodeUp != 2000 || ev.Data.NodeDown != 2000 || ev.Data.Path != 1000 {
		t.Fatalf("unexpected serving limits: %+v", ev.Data)
	}
	ip := mpbench.Loopback().Addr()
	e := remoteclient.Exit{Identity: device, Node: netip.AddrPortFrom(ip, ev.Data.Port), Service: mpbench.Service, Sources: []carrier.Source{{IP: ip}, {IP: ip}}}
	if udpBudget == 1 {
		dialed := make(chan error, 1)
		go func() {
			p, err := carrier.Dial(ctx, e.Sources[0], e.Node, e.Identity, nil)
			if p != nil {
				p.Close()
			}
			dialed <- err
		}()
		select {
		case err = <-done:
			if !errors.Is(err, carrier.ErrSendBudget) {
				t.Fatal("expected budget failure", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("server did not cancel on oversized handshake")
		}
		cancel()
		if <-dialed == nil {
			t.Fatal("completed handshake with a one-byte budget")
		}
		line := <-ready
		if !bytes.Contains(line, []byte(`"udp_sent_bytes":0`)) || !bytes.Contains(line, []byte(`"udp_send_exceeded":true`)) || !bytes.Contains(line, []byte(`"tcp_accepts":0`)) {
			t.Fatal(string(line))
		}
		return
	}
	result, err := mpbench.Run(ctx, e, mpbench.Request{Up: 20000, Down: 20000}, nil)
	if err != nil || result.Accept != 1 {
		t.Fatal(err)
	}
	for range 2 {
		line := next()
		if !bytes.Contains(line, []byte(`"ok":true`)) {
			t.Fatal("missing independent receipt", string(line))
		}
	}
	cancel()
	select {
	case err = <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("node shutdown blocked")
	}
	line := <-ready
	if !bytes.Contains(line, []byte(`"reserved_bytes":40000`)) || !bytes.Contains(line, []byte(`"tcp_accepts":1`)) {
		t.Fatal(string(line))
	}
	if udpBudget > 0 {
		var stopped struct {
			Data struct {
				Sent int `json:"udp_sent_bytes"`
			} `json:"data"`
		}
		if json.Unmarshal(line, &stopped) != nil || stopped.Data.Sent <= 20000 || stopped.Data.Sent > udpBudget || !bytes.Contains(line, []byte(`"udp_send_exceeded":false`)) {
			t.Fatal(string(line))
		}
	} else if bytes.Contains(line, []byte("udp_sent_bytes")) {
		t.Fatal("native socket should not report metered usage")
	}
}

type sink chan []byte

func (s sink) Write(p []byte) (int, error) { s <- bytes.Clone(p); return len(p), nil }

func TestModeLimits(t *testing.T) {
	a := nodeOptions(5000, 100000, 1000, flow.Earliest, true, 1024)
	b := nodeOptions(5000, 100000, 1000, flow.Balanced, false, 1024)
	if a.Budget == nil || a.ReadLimit == nil || a.ReadLimit != a.WriteLimit || b.ReadLimit == b.WriteLimit || b.Budget != nil {
		t.Fatal("wrong node scope")
	}
	for _, args := range [][]string{
		{"serve", "-budget", "0"}, {"serve", "-node-down-kbps", "0"}, {"serve", "-lifetime", "2h"},
		{"serve", "-listen", "127.0.0.1:22"}, {"serve", "-scheduler", "none"},
		{"forward"}, {"forward", "-node-ip", "9.9.9.9", "-target", "10.0.0.1:8080"},
		{"forward", "-node-ip", "9.9.9.9", "-target", "9.9.9.9:8443"},
	} {
		if err := run(t.Context(), args, io.Discard); err == nil {
			t.Fatal(args)
		}
	}
}
