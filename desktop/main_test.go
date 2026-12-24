package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func TestRecoveryCommandHelper(t *testing.T) {
	if os.Getenv("HYPOMUX_RECOVERY_TEST_HELPER") == "1" {
		main()
	}
}

func TestRecoveryCommandExitStatus(t *testing.T) {
	for _, failure := range []bool{false, true} {
		name := "success"
		if failure {
			name = "failure"
		}
		t.Run(name, func(t *testing.T) {
			directory := t.TempDir()
			if failure {
				// Reading a directory as a marker fails before any registry access.
				if err := os.Mkdir(filepath.Join(directory, "proxy-owned"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			command := exec.Command(os.Args[0], "-test.run=^TestRecoveryCommandHelper$", "--", "--recover-network")
			command.Env = append(os.Environ(), "HYPOMUX_RECOVERY_TEST_HELPER=1", "HYPOMUX_DATA_DIR="+directory)
			output, err := command.CombinedOutput()
			if failure {
				if command.ProcessState == nil || command.ProcessState.ExitCode() != 1 || !strings.Contains(string(output), "recover HypoMux system proxy") {
					t.Fatalf("exit/log mismatch: %v %s", err, output)
				}
			} else if err != nil {
				t.Fatalf("successful recovery failed: %v %s", err, output)
			}
		})
	}
}

func TestPrivilegeNormalizationPrecedesDesktopSideEffects(t *testing.T) {
	sourceBytes, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(sourceBytes)
	prepareAt := strings.Index(source, "startup.PrepareDesktopLaunch")
	if prepareAt < 0 || !strings.Contains(source[prepareAt:], "if launchSecurity.Relaunched") {
		t.Fatal("desktop entry point does not exit after a successful standard-permission relaunch")
	}
	for _, sideEffect := range []string{
		"controlapi.Listen()",
		"agent.New(",
	} {
		sideEffectAt := strings.Index(source, sideEffect)
		if sideEffectAt < 0 || prepareAt >= sideEffectAt {
			t.Fatalf("privilege normalization must precede %s: prepare=%d side-effect=%d", sideEffect, prepareAt, sideEffectAt)
		}
	}
}

func TestOrdinaryStartupDoesNotRunDestructiveRecovery(t *testing.T) {
	sourceBytes, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(sourceBytes)
	for _, forbidden := range []string{
		"CleanupZombieProcesses",
		"cleanupTunAndRoutes",
		"taskkill",
		"Remove-NetRoute",
		"Disable-PnpDevice",
	} {
		if strings.Contains(source, forbidden) {
			t.Fatalf("ordinary desktop startup still contains destructive recovery %q", forbidden)
		}
	}
	if !strings.Contains(source, "controlapi.Listen()") || !strings.Contains(source, "storage.Claim()") {
		t.Fatal("desktop startup lost its single-instance boundary")
	}
}

func TestAgentReceivesVerifiedHostPrivilege(t *testing.T) {
	sourceBytes, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(sourceBytes)
	for _, required := range []string{"runAgent(silent, background, launchSecurity)", "runAgent(false, false, launchSecurity)", "launch.WindowArguments()", "Elevated: launch.Elevated", "ProxySafe: launch.ProxyCompatible"} {
		if !strings.Contains(source, required) {
			t.Fatalf("desktop privilege decision lost at %q", required)
		}
	}
	ui, err := os.ReadFile("cmd/hypomux-ui/main.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(source, "if launchSecurity.Elevated {") || strings.Contains(string(ui), "if launch.Elevated {") {
		t.Fatal("an elevated interactive launch must not be rejected solely for its privilege")
	}
}

func TestDesktopAndAgentHaveSeparateLifetimes(t *testing.T) {
	agent, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	ui, err := os.ReadFile("cmd/hypomux-ui/main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"application.New(", "WebView2Available", "/platform/wails"} {
		if strings.Contains(string(agent), forbidden) {
			t.Fatal("agent depends on UI", forbidden)
		}
	}
	for _, forbidden := range []string{"NewEngineService", "NewSettingsService", "RestoreSystemProxy", "/engineclient"} {
		if strings.Contains(string(ui), forbidden) {
			t.Fatal("UI owns network state", forbidden)
		}
	}
	if !strings.Contains(string(ui), "SingleInstance:") || !strings.Contains(string(agent), "tray.Run(") {
		t.Fatal("missing native tray or single window boundary")
	}
}

func TestHasArgument(t *testing.T) {
	if !hasArgument([]string{"--silent", "--recover-network"}, "--recover-network") {
		t.Fatal("expected recovery argument to be found")
	}
	if hasArgument([]string{"--silent"}, "--recover-network") {
		t.Fatal("unexpected recovery argument")
	}
}

func TestRunAutoStartAccelerationUpdatesTrayStatus(t *testing.T) {
	settings := config.Defaults()
	settings.Mode = "proxy"
	statuses := make([]string, 0, 2)
	err := runAutoStartAcceleration(
		context.Background(),
		settings,
		nil,
		func(mode string) (services.EngineSnapshot, error) {
			if mode != "proxy" {
				t.Fatalf("unexpected startup mode: %s", mode)
			}
			return services.EngineSnapshot{Phase: "running", Mode: mode}, nil
		},
		func(phase string, mode string) {
			statuses = append(statuses, phase+":"+mode)
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 2 || statuses[0] != "starting:proxy" || statuses[1] != "running:proxy" {
		t.Fatalf("unexpected tray status sequence: %#v", statuses)
	}

	statuses = statuses[:0]
	expected := errors.New("startup failed")
	err = runAutoStartAcceleration(
		context.Background(),
		settings,
		nil,
		func(string) (services.EngineSnapshot, error) { return services.EngineSnapshot{}, expected },
		func(phase string, mode string) { statuses = append(statuses, phase+":"+mode) },
	)
	if !errors.Is(err, expected) {
		t.Fatalf("unexpected startup error: %v", err)
	}
	if len(statuses) != 2 || statuses[1] != "failed:proxy" {
		t.Fatalf("startup failure did not reach the tray: %#v", statuses)
	}
}

func TestRunAutoStartAccelerationWaitsForAdapters(t *testing.T) {
	settings := config.Defaults()
	settings.Mode = "tun"
	ready := false
	started := false
	statuses := make([]string, 0, 2)
	err := runAutoStartAcceleration(
		context.Background(),
		settings,
		func(context.Context) error {
			if started {
				t.Fatal("engine started before adapters became ready")
			}
			ready = true
			return nil
		},
		func(mode string) (services.EngineSnapshot, error) {
			if !ready {
				t.Fatal("engine started before readiness check completed")
			}
			started = true
			return services.EngineSnapshot{Phase: "running", Mode: mode}, nil
		},
		func(phase string, mode string) { statuses = append(statuses, phase+":"+mode) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if !started || len(statuses) != 2 || statuses[0] != "starting:tun" || statuses[1] != "running:tun" {
		t.Fatalf("unexpected automatic startup: started=%t statuses=%#v", started, statuses)
	}
}

func TestRunAutoStartAccelerationReadinessTimeoutDoesNotStart(t *testing.T) {
	settings := config.Defaults()
	settings.Mode = "proxy"
	expected := context.DeadlineExceeded
	started := false
	statuses := []string{}
	err := runAutoStartAcceleration(
		context.Background(),
		settings,
		func(context.Context) error { return expected },
		func(string) (services.EngineSnapshot, error) {
			started = true
			return services.EngineSnapshot{}, nil
		},
		func(phase string, mode string) { statuses = append(statuses, phase+":"+mode) },
	)
	if !errors.Is(err, expected) || started {
		t.Fatalf("unexpected timeout result: err=%v started=%t", err, started)
	}
	if len(statuses) != 1 || statuses[0] != "failed:proxy" {
		t.Fatalf("readiness failure did not reach the tray: %#v", statuses)
	}
}

func TestWaitForSelectedAdaptersStartsAfterMissingAdapterAppears(t *testing.T) {
	checks := 0
	err := waitForSelectedAdapters(
		context.Background(),
		[]string{"Ethernet", "WLAN"},
		time.Millisecond,
		func() ([]services.AdapterView, error) {
			checks++
			adapters := []services.AdapterView{{ID: "Ethernet"}}
			if checks >= 2 {
				adapters = append(adapters, services.AdapterView{ID: "WLAN"})
			}
			return adapters, nil
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if checks != 2 {
		t.Fatalf("adapter checks = %d, want 2", checks)
	}
}

func TestWaitForSelectedAdaptersReportsMissingAdaptersAtDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := waitForSelectedAdapters(
		ctx,
		[]string{"WLAN", "Ethernet"},
		time.Hour,
		func() ([]services.AdapterView, error) {
			return []services.AdapterView{{ID: "Ethernet"}}, nil
		},
	)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "WLAN") {
		t.Fatalf("unexpected wait error: %v", err)
	}
}

func TestShouldAutoStartAcceleration(t *testing.T) {
	settings := config.Defaults()
	settings.Autostart = true
	settings.AutoStartEngine = true
	ready := services.EngineSnapshot{Phase: "stopped"}
	if !shouldAutoStartAcceleration(true, settings, ready) {
		t.Fatal("silent boot launch should start acceleration when both preferences are enabled")
	}
	if shouldAutoStartAcceleration(false, settings, ready) {
		t.Fatal("normal interactive launch must not auto-start acceleration")
	}
	settings.Mode, settings.SystemProxyTakeover = "proxy", true
	for _, state := range []services.EngineSnapshot{
		{Phase: "stopped", Reason: "user changed proxy"}, {Phase: "stopped", Stale: true},
		{Phase: "stopped", CleanupPending: true}, {Phase: "failed"},
	} {
		if shouldAutoStartAcceleration(true, settings, state) {
			t.Fatal("automatic takeover ignored recovery status", state)
		}
	}
	previous := settings.Settings
	settings.SystemProxyTakeover = false
	if loginInputsMatch(previous, settings.Settings) || loginInputsMatch(settings.Settings, previous) {
		t.Fatal("automatic startup continued after changing takeover scope")
	}
	if !shouldAutoStartAcceleration(true, settings, services.EngineSnapshot{Phase: "stopped", Reason: "proxy notice"}) {
		t.Fatal("a local listener doesn't change Windows proxy settings")
	}
	settings.Autostart = false
	if shouldAutoStartAcceleration(true, settings, ready) {
		t.Fatal("acceleration must not auto-start when launch at startup is disabled")
	}
}

func TestBootWiFiRequestWaitsForDHCPBeforeStarting(t *testing.T) {
	calls, polls := 0, 0
	err := waitForSelectedAdapters(context.Background(), []string{"WLAN"}, time.Millisecond,
		func() ([]services.AdapterView, error) {
			polls++
			if calls < 1 {
				t.Fatal("did not request a Wi-Fi connection")
			}
			if polls < 3 {
				return nil, nil
			}
			return []services.AdapterView{{ID: "WLAN", Address: "192.0.2.1", Operational: true}}, nil
		},
		func(context.Context) error { calls++; return nil },
	)
	if err != nil || polls != 3 {
		t.Fatalf("did not wait for an addressed adapter: polls=%d err=%v", polls, err)
	}
}

func TestBootWiFiFailurePreservesUsefulReasonAndDoesNotStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	err := waitForSelectedAdapters(ctx, []string{"WLAN"}, time.Millisecond,
		func() ([]services.AdapterView, error) { cancel(); return nil, nil },
		func(context.Context) error { return errors.New("Wi-Fi disabled by policy") },
	)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "disabled by policy") {
		t.Fatalf("lost diagnosis: %v", err)
	}
}

func TestBootWiFiCancellationDoesNotContinueWaiting(t *testing.T) {
	err := waitForSelectedAdapters(context.Background(), []string{"WLAN"}, time.Hour,
		func() ([]services.AdapterView, error) {
			t.Fatal("continued after startup was disabled")
			return nil, nil
		},
		func(context.Context) error { return context.Canceled },
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPrepareBootWiFiHonorsLivePreferences(t *testing.T) {
	expected := config.Defaults().Settings
	expected.Autostart, expected.AutoStartEngine = true, true
	expected.SelectedAdapterIDs = []string{"WLAN"}
	current := expected
	calls := 0
	connect := func(context.Context, []string) error { calls++; return nil }
	if err := prepareBootWiFi(context.Background(), expected, current, connect); err != nil || calls != 0 {
		t.Fatal("disabled Wi-Fi feature made a connection request")
	}
	current.AutoConnectWiFi = true
	if err := prepareBootWiFi(context.Background(), expected, current, connect); err != nil || calls != 1 {
		t.Fatal("enabled Wi-Fi feature did not connect")
	}
	current.AutoConnectWiFi = false
	if err := prepareBootWiFi(context.Background(), expected, current, connect); err != nil || calls != 1 {
		t.Fatal("Wi-Fi requests continued after switch was turned off")
	}
	current.AutoStartEngine = false
	if err := prepareBootWiFi(context.Background(), expected, current, connect); !errors.Is(err, context.Canceled) {
		t.Fatal("startup continued after automatic acceleration was disabled")
	}
	current = expected
	stopped, stop := context.WithCancel(t.Context())
	stop()
	current.AutoConnectWiFi = true
	if err := prepareBootWiFi(stopped, expected, current, connect); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("cancelled login sent a Wi-Fi request")
	}
	current = expected
	current.SelectedAdapterIDs = []string{"new-WLAN"}
	if err := prepareBootWiFi(context.Background(), expected, current, connect); !errors.Is(err, context.Canceled) {
		t.Fatal("startup continued with obsolete adapter selection")
	}
}
