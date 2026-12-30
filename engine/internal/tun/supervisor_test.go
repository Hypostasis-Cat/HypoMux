package tun

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/fileintegrity"
)

type testContainment struct {
	closed atomic.Int32
}

func (c *testContainment) Close() error {
	c.closed.Add(1)
	return nil
}

func TestSupervisorActivatesStopsAndCleansExactRun(t *testing.T) {
	supervisor, cleanupCalls, containment := testSupervisor(t, "stable")
	var checked, ready atomic.Bool
	supervisor.SetHandlers(func(message string) {
		if strings.Contains(message, "configuration check passed") {
			checked.Store(true)
		}
		if strings.Contains(message, "[sing-box:stderr] helper-ready") {
			ready.Store(true)
		}
	}, nil)
	// A busy host may take longer than the fake readiness interval to
	// launch the helper. Do not stop it before its first log was read.
	supervisor.startupReady = func(string) bool { return ready.Load() }
	cfg := testConfig(t)
	cfg.StartupTimeout = 3 * time.Second
	status, err := supervisor.Activate(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Activate() failed: %v", err)
	}
	if status.State != StateRunning || status.PID <= 0 ||
		status.StartedAt == nil {
		t.Fatalf("running status = %#v", status)
	}
	stopped, err := supervisor.Stop(context.Background())
	if err != nil {
		t.Fatalf("Stop() failed: %v", err)
	}
	if stopped.State != StateStopped || stopped.PID != 0 {
		t.Fatalf("stopped status = %#v", stopped)
	}
	if got := cleanupCalls.Load(); got != 2 {
		t.Fatalf("cleanup calls = %d, want preflight + stop", got)
	}
	if containment.closed.Load() == 0 {
		t.Fatal("process containment was not closed")
	}
	if !checked.Load() || !ready.Load() {
		t.Fatal("missing configuration check or readiness log")
	}
}

func TestSupervisorReturnsWhenTunInterfaceIsReady(t *testing.T) {
	supervisor, _, _ := testSupervisor(t, "stable")
	var observedAddress string
	supervisor.startupReady = func(address string) bool {
		observedAddress = address
		return address == "10.255.255.1"
	}
	supervisor.readyStableFor = 20 * time.Millisecond
	config := testConfig(t)
	if err := os.WriteFile(config.ConfigPath, []byte(`{"inbounds":[{"type":"tun","interface_name":"HypoMux-Tun","address":["10.255.255.1/30","fdfe:dcba:9876::1/126"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	config.StartupTimeout = 900 * time.Millisecond
	started := time.Now()
	if _, err := supervisor.Activate(context.Background(), config); err != nil {
		t.Fatalf("Activate() failed: %v", err)
	}
	if observedAddress != "10.255.255.1" {
		t.Fatalf("readiness address = %q", observedAddress)
	}
	if elapsed := time.Since(started); elapsed >= 500*time.Millisecond {
		t.Fatalf("ready activation took %v", elapsed)
	}
	if _, err := supervisor.Stop(context.Background()); err != nil {
		t.Fatalf("Stop() failed: %v", err)
	}
}

func TestSupervisorTreatsStartupTimeoutAsFailure(t *testing.T) {
	supervisor, cleanupCalls, _ := testSupervisor(t, "stable")
	supervisor.startupReady = func(string) bool { return false }
	config := testConfig(t)
	config.StartupTimeout = 140 * time.Millisecond
	status, err := supervisor.Activate(context.Background(), config)
	if err == nil || status.State != StateFailed {
		t.Fatalf("startup timeout must fail: status=%#v err=%v", status, err)
	}
	if !strings.Contains(status.LastError, "did not become ready") || status.PID != 0 {
		t.Fatalf("timeout failure lost readiness evidence: %#v", status)
	}
	if cleanupCalls.Load() != 2 {
		t.Fatalf("timeout cleanup calls = %d, want preflight + failed-run cleanup", cleanupCalls.Load())
	}
}

func TestSupervisorRejectsMissingOwnedAddressBeforeCleanup(t *testing.T) {
	supervisor, cleanupCalls, _ := testSupervisor(t, "stable")
	config := testConfig(t)
	if err := os.WriteFile(config.ConfigPath, []byte(`{"inbounds":[{"type":"tun","interface_name":"other-tun","address":["10.255.255.1/30"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	status, err := supervisor.Activate(context.Background(), config)
	if err == nil || status.State != StateFailed || cleanupCalls.Load() != 0 {
		t.Fatalf("status=%#v err=%v cleanup=%d", status, err, cleanupCalls.Load())
	}
}

func TestSupervisorRejectsConfigBeforeNetworkCleanup(t *testing.T) {
	supervisor, cleanupCalls, _ := testSupervisor(t, "check-fails")
	status, err := supervisor.Activate(
		context.Background(),
		testConfig(t),
	)
	if err == nil {
		t.Fatal("invalid sidecar configuration unexpectedly activated")
	}
	if status.State != StateFailed ||
		!strings.Contains(status.LastError, "synthetic-check-failure") {
		t.Fatalf("failed status = %#v, err=%v", status, err)
	}
	if cleanupCalls.Load() != 0 {
		t.Fatal("network cleanup ran before configuration validation")
	}
}

const credentialEcho = "remote_a testUserAlpha:testPassAlpha remote_b testUserBeta:testUserAlphaBeta local-rate"

func TestSupervisorRedactsOnlyStagedRemoteCredentials(t *testing.T) {
	for _, mode := range []string{"echo-check", "echo-exit"} {
		t.Run(mode, func(t *testing.T) {
			s, _, _ := testSupervisor(t, mode)
			staged := testConfig(t)
			data := `{"inbounds":[{"type":"tun","interface_name":"HypoMux-Tun","address":["172.19.0.1/30"]}],
				"outbounds":[
					{"type":"socks","tag":"remote_a","username":"testUserAlpha","password":"testPassAlpha"},
					{"type":"socks","tag":"remote_b","username":"testUserBeta","password":"testUserAlphaBeta"},
					{"type":"socks","tag":"app-0","password":"local-rate"}
				]}`
			if err := os.WriteFile(staged.ConfigPath, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			// The original path has no secrets. Only the staged copy is
			// relevant to the process and its diagnostics.
			s.stageConfig = func(*Config) (string, func(), error) {
				return staged.ConfigPath, func() {}, nil
			}
			logs, failed := make(chan string, 16), make(chan Status, 1)
			s.SetHandlers(func(line string) { logs <- line }, func(status Status) { failed <- status })
			cfg := testConfig(t)
			cfg.StartupTimeout = 3 * time.Second
			status, err := s.Activate(t.Context(), cfg)
			if err == nil || status.State != StateFailed {
				t.Fatal("expected simulated sidecar failure")
			}
			check := func(detail string) {
				t.Helper()
				if strings.Contains(detail, "testUser") || strings.Contains(detail, "testPass") ||
					strings.Contains(detail, "Alpha") || strings.Contains(detail, "Beta") ||
					!strings.Contains(detail, "remote_a [redacted]:[redacted] remote_b [redacted]:[redacted] local-rate") {
					t.Fatal("unexpected credential exposure or lost unrelated diagnostic")
				}
			}
			check(err.Error())
			check(status.LastError)
			check(s.Status().LastError)
			if mode == "echo-check" {
				return
			}
			select {
			case event := <-failed:
				check(event.LastError)
			case <-time.After(3 * time.Second):
				t.Fatal("missing failure event")
			}
			streams := map[string]bool{}
			timeout := time.After(3 * time.Second)
			for len(streams) < 2 {
				select {
				case line := <-logs:
					if strings.HasPrefix(line, "[sing-box:") {
						check(line)
						stream, _, _ := strings.Cut(line, "]")
						streams[stream] = true
					}
				case <-timeout:
					t.Fatal("missing sidecar log")
				}
			}
		})
	}
}

func TestSupervisorReportsEarlyAndUnexpectedExit(t *testing.T) {
	supervisor, cleanupCalls, _ := testSupervisor(t, "early-exit")
	unexpected := make(chan Status, 1)
	supervisor.SetHandlers(nil, func(status Status) {
		unexpected <- status
	})

	status, err := supervisor.Activate(
		context.Background(),
		testConfig(t),
	)
	if err == nil {
		t.Fatal("early sidecar exit unexpectedly activated")
	}
	if status.State != StateFailed || status.ExitCode == nil ||
		*status.ExitCode != 17 || status.Generation == 0 {
		t.Fatalf("early-exit status = %#v", status)
	}
	select {
	case event := <-unexpected:
		if event.State != StateFailed ||
			event.Generation != status.Generation ||
			!strings.Contains(event.LastError, "helper-crashed") {
			t.Fatalf("unexpected-exit callback = %#v", event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unexpected-exit callback was not delivered")
	}
	if cleanupCalls.Load() != 2 {
		t.Fatalf("early-exit cleanup calls = %d", cleanupCalls.Load())
	}
}

func TestSupervisorConcurrentStopIsIdempotent(t *testing.T) {
	supervisor, _, _ := testSupervisor(t, "stable")
	if _, err := supervisor.Activate(
		context.Background(),
		testConfig(t),
	); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	errorsSeen := make(chan error, 8)
	for range 8 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			_, err := supervisor.Stop(context.Background())
			errorsSeen <- err
		}()
	}
	workers.Wait()
	close(errorsSeen)
	for err := range errorsSeen {
		if err != nil {
			t.Fatalf("concurrent Stop() failed: %v", err)
		}
	}
	if supervisor.Status().State != StateStopped {
		t.Fatalf("final status = %#v", supervisor.Status())
	}
}

func TestSupervisorGracefulStopTimeoutStillKillsAndCleans(t *testing.T) {
	supervisor, cleanupCalls, containment := testSupervisor(t, "stable")
	supervisor.stopGrace = 40 * time.Millisecond
	// Simulate a delivered interrupt that the core ignores.
	supervisor.interrupt = func(context.Context, *os.Process) error {
		if containment.closed.Load() != 0 {
			t.Error("containment closed before interrupt")
		}
		return nil
	}
	if _, err := supervisor.Activate(context.Background(), testConfig(t)); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if _, err := supervisor.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed < supervisor.stopGrace || elapsed > 2*time.Second {
		t.Fatalf("unbounded grace/fallback: %v", elapsed)
	}
	if containment.closed.Load() == 0 || cleanupCalls.Load() != 2 {
		t.Fatal("fallback did not release containment and clean network state")
	}
}

func TestSupervisorCanceledStopStillTerminates(t *testing.T) {
	supervisor, _, containment := testSupervisor(t, "stable")
	supervisor.interrupt = func(context.Context, *os.Process) error {
		t.Error("interrupt attempted after cancellation")
		return nil
	}
	if _, err := supervisor.Activate(context.Background(), testConfig(t)); err != nil {
		t.Fatal(err)
	}
	run := supervisor.run
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	supervisor.Stop(ctx)
	select {
	case <-run.done:
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation left core running")
	}
	if containment.closed.Load() == 0 {
		t.Fatal("cancellation leaked containment")
	}
}

func testSupervisor(
	t *testing.T,
	mode string,
) (*Supervisor, *atomic.Int32, *testContainment) {
	t.Helper()
	supervisor := NewSupervisor()
	var cleanupCalls atomic.Int32
	containment := &testContainment{}
	supervisor.cleanup = func(context.Context) error {
		cleanupCalls.Add(1)
		return nil
	}
	supervisor.contain = func(*os.Process) (processContainment, error) {
		return containment, nil
	}
	supervisor.configure = func(*exec.Cmd) {}
	supervisor.interrupt = func(context.Context, *os.Process) error { return fmt.Errorf("helper has no console") }
	supervisor.stageConfig = func(config *Config) (string, func(), error) {
		return config.ConfigPath, func() {}, nil
	}
	if mode == "stable" {
		supervisor.startupReady = func(string) bool { return true }
		supervisor.readyStableFor = 10 * time.Millisecond
	} else {
		supervisor.startupReady = func(string) bool { return false }
	}
	supervisor.command = func(
		ctx context.Context,
		_ string,
		arguments ...string,
	) *exec.Cmd {
		helperArguments := []string{
			"-test.run=TestTunSidecarHelperProcess",
			"--",
		}
		helperArguments = append(helperArguments, arguments...)
		command := exec.CommandContext(ctx, os.Args[0], helperArguments...)
		command.Env = append(
			os.Environ(),
			// Race's default one-second exit sleep belongs to diagnostics,
			// not the simulated sing-box config check's startup latency.
			"GORACE="+os.Getenv("GORACE")+" atexit_sleep_ms=0",
			"HYPOMUX_TUN_HELPER=1",
			"HYPOMUX_TUN_HELPER_MODE="+mode,
		)
		return command
	}
	return supervisor, &cleanupCalls, containment
}

func testConfig(t *testing.T) Config {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	configPath := t.TempDir() + string(os.PathSeparator) + "config.json"
	if err := os.WriteFile(configPath, []byte(`{"inbounds":[{"type":"tun","interface_name":"HypoMux-Tun","address":["172.19.0.1/30"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return Config{
		Executable:     executable,
		ConfigPath:     configPath,
		StartupTimeout: 120 * time.Millisecond,
	}
}

func TestNormalizeConfigEnforcesPinnedExecutableDigest(t *testing.T) {
	directory := t.TempDir()
	executable := directory + string(os.PathSeparator) + "sing-box.exe"
	configPath := directory + string(os.PathSeparator) + "config.json"
	if err := os.WriteFile(executable, []byte("trusted-sidecar"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte(`{"inbounds":[{"type":"tun","interface_name":"HypoMux-Tun","address":["172.19.0.1/30"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	digest, err := fileintegrity.SHA256(executable)
	if err != nil {
		t.Fatal(err)
	}
	config := Config{
		Executable:       executable,
		ExecutableSHA256: digest,
		ConfigPath:       configPath,
		StartupTimeout:   time.Second,
	}
	if _, err := normalizeConfig(config); err != nil {
		t.Fatalf("trusted executable was rejected: %v", err)
	}
	if err := os.WriteFile(executable, []byte("mutated-sidecar"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeConfig(config); err == nil {
		t.Fatal("modified executable passed its pinned digest")
	}
}

func TestNormalizeConfigEnforcesPinnedConfigurationDigest(t *testing.T) {
	config := testConfig(t)
	digest, err := fileintegrity.SHA256(config.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	config.ConfigSHA256 = digest
	if _, err := normalizeConfig(config); err != nil {
		t.Fatalf("trusted configuration was rejected: %v", err)
	}
	if err := os.WriteFile(config.ConfigPath, []byte(`{"tampered":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeConfig(config); err == nil {
		t.Fatal("modified configuration passed its pinned digest")
	}
}

func TestTunSidecarHelperProcess(t *testing.T) {
	if os.Getenv("HYPOMUX_TUN_HELPER") != "1" {
		return
	}
	separator := -1
	for index, argument := range os.Args {
		if argument == "--" {
			separator = index
			break
		}
	}
	if separator < 0 || separator+1 >= len(os.Args) {
		os.Exit(90)
	}
	action := os.Args[separator+1]
	mode := os.Getenv("HYPOMUX_TUN_HELPER_MODE")
	switch action {
	case "check":
		if mode == "echo-check" {
			// The retained 32 KiB tail starts inside a password.
			end := "\n" + credentialEcho + "\n"
			_, _ = fmt.Fprint(os.Stderr, "testPassAlpha"+strings.Repeat("x", 32*1024-len(end)-5)+end)
			os.Exit(9)
		}
		if mode == "check-fails" {
			_, _ = fmt.Fprintln(os.Stderr, "synthetic-check-failure")
			os.Exit(9)
		}
		os.Exit(0)
	case "run":
		if mode == "echo-exit" {
			_, _ = fmt.Fprintln(os.Stdout, credentialEcho)
			_, _ = fmt.Fprintln(os.Stderr, credentialEcho)
			time.Sleep(50 * time.Millisecond)
			os.Exit(17)
		}
		_, _ = fmt.Fprintln(os.Stderr, "helper-ready")
		if mode == "early-exit" {
			_, _ = fmt.Fprintln(os.Stderr, "helper-crashed")
			os.Exit(17)
		}
		for {
			time.Sleep(time.Second)
		}
	default:
		os.Exit(91)
	}
}
