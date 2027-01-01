//go:build windows

package services

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

// Exercise the real TUN pool and bundled sing-box controller. A loopback
// inbound replaces the virtual adapter so no routes or proxy settings change.
func TestTUNTrafficLoopback(t *testing.T) {
	path := os.Getenv("HYPOMUX_TEST_ENGINE_PATH")
	if path == "" {
		t.Skip("set HYPOMUX_TEST_ENGINE_PATH to a freshly built Core")
	}
	dir := t.TempDir()
	t.Setenv("HYPOMUX_ENGINE_PATH", path)
	t.Setenv("HYPOMUX_DATA_DIR", dir)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	s := &EngineService{client: engineclient.New(), settings: config.New(), runtimeBindingMode: "tun"}
	defer s.client.Close()
	if _, err := s.client.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	var started engineStartResult
	var channels []map[string]any
	for _, name := range []string{"aggregation", "nic_ethernet", "nic_wifi"} {
		channels = append(channels, map[string]any{"name": name, "adapter_names": []string{"loopback"}})
	}
	if err := s.client.Request(ctx, "engine.start", map[string]any{
		"mode": "tun_tcp_pool", "channels": channels, "listen_host": "127.0.0.1",
		"adapters": []map[string]any{{"name": "loopback", "source_ip": "127.0.0.1"}},
	}, &started); err != nil {
		t.Fatal(err)
	}
	exe, err := resolveRuntimeAsset("sing-box.exe")
	if err != nil {
		t.Fatal(err)
	}
	api, err := reserveClashAPI()
	if err != nil {
		t.Fatal(err)
	}
	probe := listenUpstreamTest(t)
	address := probe.Addr().String()
	port := probe.Addr().(*net.TCPAddr).Port
	data, err := json.Marshal(map[string]any{
		"log":          map[string]any{"level": "warn"},
		"inbounds":     []any{map[string]any{"type": "socks", "listen": "127.0.0.1", "listen_port": port}},
		"outbounds":    []any{map[string]any{"type": "direct", "tag": "system-direct"}},
		"experimental": map[string]any{"clash_api": map[string]any{"external_controller": api.Endpoint, "secret": api.Secret}},
	})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "traffic.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "run", "-c", file)
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	probe.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	s.activeTUN.traffic = startTUNTraffic(api)
	defer s.clearTUNResourcesLocked()
	store := observe.New(EngineSnapshot{})
	waitFor := func(ready func(EngineSnapshot) bool) EngineSnapshot {
		t.Helper()
		for {
			snap, err := s.SampleForAgent(ctx)
			if err != nil {
				t.Fatal(err)
			}
			store.Publish(snap)
			if ready(snap) {
				return snap
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	waitFor(func(s EngineSnapshot) bool { return s.TUN != nil })
	payload := bytes.Repeat([]byte("d"), 8<<20)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(payload) }))
	defer origin.Close()
	download := func(endpoint string) {
		t.Helper()
		transport := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "socks5", Host: endpoint})}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		resp, err := client.Get(origin.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if n, err := io.Copy(io.Discard, resp.Body); err != nil || n != int64(len(payload)) {
			t.Fatalf("loopback download: %d bytes, %v", n, err)
		}
	}
	download(address)
	direct := waitFor(func(s EngineSnapshot) bool { return s.TUN != nil && s.TUN.Download > 0 })
	history := store.Read().History
	if direct.DownloadBPS != 0 || direct.SessionBytes != 0 || history[len(history)-1].TUN != direct.TUN {
		t.Fatal("direct download was mixed into Core accounting or lost from history")
	}
	t.Logf("direct download: TUN %.0f B/s, Core %.0f B/s", direct.TUN.Download, direct.DownloadBPS)
	download(started.Endpoints.Channels["aggregation"])
	aggregated := waitFor(func(s EngineSnapshot) bool { return s.DownloadBPS > 0 })
	if aggregated.SessionBytes < int64(len(payload)) || len(aggregated.Adapters) != 1 || aggregated.Adapters[0].DownloadBPS <= 0 {
		t.Fatal("TUN pool download missing", aggregated)
	}
	t.Logf("aggregation download: Core %.0f B/s", aggregated.DownloadBPS)
}
