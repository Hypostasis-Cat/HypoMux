package services

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/systemproxy"
)

// The explicit system takeover integration launches this test executable
// as its child, just as the packaged Agent dispatches its native helper.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == systemproxy.GuardArgument {
		if systemproxy.RunGuard() != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func TestRealProxyStartStopAndNetworkRestore(t *testing.T) {
	if os.Getenv("HYPOMUX_RUN_NETWORK_TEST") != "1" {
		t.Skip("set HYPOMUX_RUN_NETWORK_TEST=1 for the explicit Windows network lifecycle check")
	}
	enginePath := os.Getenv("HYPOMUX_NETWORK_TEST_ENGINE")
	if enginePath == "" {
		enginePath = filepath.Clean(filepath.Join("..", "..", "..", "..", "hypomux-engine.exe"))
	}
	enginePath, err := filepath.Abs(enginePath)
	if err != nil {
		t.Fatalf("resolve real Core path: %v", err)
	}
	if _, err := os.Stat(enginePath); err != nil {
		t.Skip("real hypomux-engine.exe is not available")
	}
	t.Setenv("HYPOMUX_ENGINE_PATH", enginePath)
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	nextSettings := settings.Get()
	nextSettings.SOCKSPort = 18080
	nextSettings.HTTPPort = 18081
	if _, err := settings.UpdateFields(nextSettings.Settings, []string{"http_port", "socks_port"}); err != nil {
		t.Fatal(err)
	}

	adapters := NewAdapterService(settings)
	available, err := adapters.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(available) == 0 {
		t.Skip("no active IPv4 or IPv6 adapter is available")
	}
	if name := os.Getenv("HYPOMUX_NETWORK_TEST_ADAPTER"); name != "" {
		found := false
		for index, adapter := range available {
			if adapter.Name == name {
				available[0], available[index] = available[index], available[0]
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("requested network test adapter is unavailable: %s", name)
		}
	}
	available[0].Selected = true
	if _, err := adapters.SaveSelection("proxy", true, available); err != nil {
		t.Fatal(err)
	}
	engine := NewEngineService(settings, adapters)
	started := false
	defer func() {
		if started {
			_, _ = engine.Stop()
		}
		engine.Shutdown()
	}()
	snapshot, err := engine.Start("proxy")
	if err != nil {
		t.Fatal(err)
	}
	started = true
	if snapshot.Phase != "running" {
		t.Fatalf("start phase = %q", snapshot.Phase)
	}
	stopped, err := engine.Stop()
	started = false
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Phase != "stopped" {
		t.Fatalf("stop phase = %q", stopped.Phase)
	}
	if _, err := os.Stat(filepath.Join(settingsDirectory(), "proxy-owned")); !os.IsNotExist(err) {
		t.Fatalf("proxy ownership marker remains after stop: %v", err)
	}
}
