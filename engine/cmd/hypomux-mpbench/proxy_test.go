package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/mpbench"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/multipath/identity"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/relay"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/remoteclient"
)

type eventStream chan []byte

func (s eventStream) Write(p []byte) (int, error) { s <- bytes.Clone(p); return len(p), nil }

func TestProxyAndPlan(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	dir := t.TempDir()
	client, node := filepath.Join(dir, "dev"), filepath.Join(dir, "node")
	if err := run(ctx, []string{"init", "-identity", client}, new(bytes.Buffer)); err != nil {
		t.Fatal(err)
	}
	if _, err := identity.Generate(node, true); err != nil {
		t.Fatal(err)
	}
	id, err := identity.Load(node, filepath.Join(client, identity.Certificate), true)
	if err != nil {
		t.Fatal(err)
	}
	target, err := mpbench.ListenTarget(2 << 20)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	srv, err := relay.Listen(relay.Config{Listen: mpbench.Loopback(), Identity: id, Target: target.Addr(), Service: mpbench.Service})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 3)
	go func() { done <- srv.Serve(ctx) }()
	go func() { done <- target.Serve(ctx) }()
	plan := remoteclient.Plan{
		Version: 1,
		Nodes: []remoteclient.Node{
			{ID: "one", Endpoint: srv.Addr(), Identity: "dev", Peer: "node/identity.pem"},
			{ID: "other", Endpoint: netip.MustParseAddrPort("127.0.0.1:1"), Identity: "missing", Peer: "missing.pem"},
		},
		Adapters: []remoteclient.Adapter{
			{ID: "a", Source: mpbench.Loopback().Addr(), Nodes: []string{"one", "other"}},
			{ID: "b", Source: mpbench.Loopback().Addr(), Nodes: []string{"one"}},
		},
		Exits: []remoteclient.Binding{
			{ID: "remote_one", Node: "one", Adapters: []string{"a", "b"}},
			{ID: "remote_other", Node: "other", Adapters: []string{"a"}},
		},
	}
	b, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "plan.json")
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = remoteclient.LoadExit(path, "remote_other", mpbench.Service); err == nil {
		t.Fatal("missing credentials accepted")
	}
	args := []string{"-plan", path, "-exit", "remote_one", "-target", "bench", "-scheduler", "eta"}
	ev := make(eventStream, 4)
	auth := remoteclient.NewCredentials()
	go func() { done <- proxy(ctx, args, strings.NewReader(auth.User+":"+auth.Password+"\r\n"), ev) }()
	var ready struct {
		Port uint16 `json:"tcp_port"`
	}
	select {
	case err = <-done:
		t.Fatal("premature shutdown", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case line := <-ev:
		if err = json.Unmarshal(line, &ready); err != nil || ready.Port < 1024 || bytes.Contains(line, []byte(auth.Password)) {
			t.Fatal("invalid readiness event")
		}
	}
	addr := netip.AddrPortFrom(mpbench.Loopback().Addr(), ready.Port)
	if _, err = remoteclient.DialSOCKS(ctx, addr, mpbench.Service, remoteclient.NewCredentials()); err == nil {
		t.Fatal("wrong secret accepted")
	}
	if _, err = remoteclient.DialSOCKS(ctx, addr, netip.MustParseAddrPort("127.0.0.1:9999"), auth); err == nil {
		t.Fatal("wrong target accepted")
	}
	if target.Count() != 0 {
		t.Fatal("rejected request reached origin")
	}
	c, err := remoteclient.DialSOCKS(ctx, addr, mpbench.Service, auth)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r, err := mpbench.Application(ctx, c, mpbench.Request{Up: 500000, Down: 500000})
	if err != nil || r.Accept != 1 || r.Upload.Bytes != 500000 || r.Download.Bytes != 500000 {
		t.Fatal("one TCP duplex", err)
	}
	var out bytes.Buffer
	if err = run(ctx, []string{"run", "-plan", path, "-exit", "remote_one", "-up", "200000", "-down", "0", "-kbps", "0"}, &out); err != nil {
		t.Fatal(err)
	}
	var result mpbench.Result
	if err = json.Unmarshal(out.Bytes(), &result); err != nil || result.Accept != 2 || len(result.Flow.Paths) != 2 || target.Count() != 2 {
		t.Fatal("selected profile", err)
	}
	cancel()
	for range 3 {
		select {
		case err = <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("shutdown blocked")
		}
	}
	select {
	case line := <-ev:
		if bytes.Contains(line, []byte(auth.Password)) || !bytes.Contains(line, []byte("stopped")) {
			t.Fatal("invalid terminal event")
		}
	default:
		t.Fatal("no final event")
	}
}

func TestPrivateInput(t *testing.T) {
	for _, line := range []string{"", "x:y\n", "x:0123456789abcdef", ":0123456789abcdef\n", "a:x\x00abcdefghijklmnop\n", strings.Repeat("z", 256) + ":0123456789abcdef\n", "username:" + strings.Repeat("x", 1024) + "\n"} {
		if _, err := readCredentials(strings.NewReader(line)); err == nil {
			t.Fatal("bad credential accepted")
		}
	}
}

func TestBenchmarkGates(t *testing.T) {
	v := [][3]float64{{20, 19, 36}, {20, 20, 36}, {20, 18, 36}, {21, 20, 36}, {20, 19, 17}}
	ok := summarize("up", v, 0.4, true, 0)
	if !ok.Passed || ok.Wins != 4 || ok.Speedup != 1.8 || ok.AMbps != 20 || ok.ABMbps != 36 {
		t.Fatal(ok)
	}
	if summarize("down", v, 0.4, false, 0).Passed || summarize("down", v, 0.4, true, 1).Passed ||
		summarize("up", v[:4], 0.4, true, 0).Passed || summarize("up", v, 0.24, true, 0).Passed {
		t.Fatal("overstated evidence")
	}
	v[0][0] = 0
	if summarize("up", v, 0.49, true, 0).Passed {
		t.Fatal("zero denominator")
	}
}

func TestRejectUnsafeArgs(t *testing.T) {
	for _, args := range [][]string{
		{"run", "-plan", "plan", "-exit", "remote_one", "-node", "127.0.0.1:7443"},
		{"self", "-paths", "5"}, {"self", "-kbps", "4,-1"}, {"self", "-paths", "2", "-rtt", "30ms,40ms,50ms"},
		{"self", "-scheduler", "unknown"}, {"self", "-up", "0"}, {"self", "-cut", "3"}, {"self", "-input-kbps", "-1"},
		{"run", "-plan", "x"}, {"proxy", "-port", "22"}, {"matrix", "-rounds", "0"}, {"matrix", "-payload-percent", "150"},
	} {
		if err := run(t.Context(), args, new(bytes.Buffer)); err == nil {
			t.Fatal("invalid args accepted", args)
		}
	}
}
