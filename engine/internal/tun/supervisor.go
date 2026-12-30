package tun

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/fileintegrity"
)

const (
	defaultStartupTimeout = 20 * time.Second
	defaultReadyStableFor = 750 * time.Millisecond
	configCheckTimeout    = 10 * time.Second
	cleanupTimeout        = 15 * time.Second
	gracefulStopTimeout   = 5 * time.Second
	maxLogLineBytes       = 64 * 1024
	tunInterfaceName      = "HypoMux-Tun"
)

type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateStopping State = "stopping"
	StateFailed   State = "failed"
)

type Config struct {
	Executable             string
	ExecutableSHA256       string
	ConfigPath             string
	ConfigSHA256           string
	RequireProtectedConfig bool
	StartupTimeout         time.Duration
	protected              *protectedConfig
}

type Status struct {
	State      State      `json:"state"`
	Generation uint64     `json:"generation,omitempty"`
	PID        int        `json:"pid,omitempty"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	ExitedAt   *time.Time `json:"exited_at,omitempty"`
	ExitCode   *int       `json:"exit_code,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
	ConfigPath string     `json:"config_path,omitempty"`
}

type commandFactory func(
	context.Context,
	string,
	...string,
) *exec.Cmd

type processContainment interface {
	Close() error
}

type sidecarRun struct {
	command      *exec.Cmd
	done         chan struct{}
	exited       chan struct{}
	intentional  atomic.Bool
	containment  processContainment
	removeConfig func()
	generation   uint64
	configPath   string
	startedAt    time.Time
	stderrMu     sync.Mutex
	lastStderr   string

	// waitProcess owns cleanup until done closes. Later Stop calls hold
	// stopMu and retry only the operations that actually failed.
	networkClean bool
	jobClosed    bool
	cleanupErr   error
}

type Supervisor struct {
	mu     sync.Mutex
	stopMu sync.Mutex
	status Status
	run    *sidecarRun

	command        commandFactory
	cleanup        func(context.Context) error
	contain        func(*os.Process) (processContainment, error)
	configure      func(*exec.Cmd)
	interrupt      func(context.Context, *os.Process) error
	stopGrace      time.Duration
	stageConfig    func(*Config) (string, func(), error)
	onLog          func(string)
	onUnexpected   func(Status)
	startupReady   func(string) bool
	readyStableFor time.Duration
	nextGeneration uint64
}

func NewSupervisor() *Supervisor {
	return &Supervisor{
		status:         Status{State: StateStopped},
		command:        exec.CommandContext,
		cleanup:        cleanupPlatform,
		contain:        containProcess,
		configure:      configureProcess,
		interrupt:      interruptProcess,
		stopGrace:      gracefulStopTimeout,
		stageConfig:    stageTrustedConfig,
		startupReady:   tunPlatformReady,
		readyStableFor: defaultReadyStableFor,
	}
}

func (s *Supervisor) SetHandlers(
	onLog func(string),
	onUnexpected func(Status),
) {
	s.mu.Lock()
	s.onLog = onLog
	s.onUnexpected = onUnexpected
	s.mu.Unlock()
}

func (s *Supervisor) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *Supervisor) Activate(ctx context.Context, config Config) (Status, error) {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()

	normalized, err := normalizeConfig(config)
	if err != nil {
		return s.Status(), err
	}
	s.mu.Lock()
	if s.run != nil || (s.status.State != StateStopped && s.status.State != StateFailed) {
		state := s.status.State
		s.mu.Unlock()
		return s.Status(), fmt.Errorf("TUN sidecar cannot start from %s", state)
	}
	s.mu.Unlock()

	stagedConfigPath, removeStagedConfig, err := s.stageConfig(&normalized)
	if err != nil {
		return s.Status(), err
	}
	configOwnedByRun := false
	defer func() {
		if !configOwnedByRun && removeStagedConfig != nil {
			removeStagedConfig()
		}
	}()
	normalized.ConfigPath = stagedConfigPath
	s.mu.Lock()
	s.nextGeneration++
	generation := s.nextGeneration
	s.status = Status{
		State:      StateStarting,
		Generation: generation,
		ConfigPath: normalized.ConfigPath,
	}
	s.mu.Unlock()

	staged, err := inspectStagedConfig(normalized)
	if err != nil {
		s.failStart(err)
		return s.Status(), err
	}
	if err := s.validateConfig(ctx, normalized, staged); err != nil {
		s.failStart(err)
		return s.Status(), err
	}
	s.emitLog("[TUN] sing-box configuration check passed")
	s.emitLog("[TUN] expected IPv4 address: " + staged.address)
	if err := s.cleanupWithTimeout(ctx); err != nil {
		err = fmt.Errorf("clean stale HypoMux TUN state: %w", err)
		s.failStart(err)
		return s.Status(), err
	}

	command := s.command(
		context.Background(),
		normalized.Executable,
		"run",
		"-c",
		normalized.ConfigPath,
	)
	command.Dir = filepath.Dir(normalized.Executable)
	s.configure(command)
	stdout, err := command.StdoutPipe()
	if err != nil {
		s.failStart(err)
		return s.Status(), fmt.Errorf("open sing-box stdout: %w", err)
	}
	stderr, err := command.StderrPipe()
	if err != nil {
		s.failStart(err)
		return s.Status(), fmt.Errorf("open sing-box stderr: %w", err)
	}
	if err := command.Start(); err != nil {
		s.failStart(err)
		return s.Status(), fmt.Errorf("start sing-box: %w", err)
	}
	containment, err := s.contain(command.Process)
	if err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		s.failStart(err)
		return s.Status(), fmt.Errorf("contain sing-box process: %w", err)
	}

	startedAt := time.Now().UTC()
	run := &sidecarRun{
		command:      command,
		done:         make(chan struct{}),
		exited:       make(chan struct{}),
		containment:  containment,
		removeConfig: removeStagedConfig,
		generation:   generation,
		configPath:   normalized.ConfigPath,
		startedAt:    startedAt,
	}
	configOwnedByRun = true
	s.mu.Lock()
	s.run = run
	s.status.PID = command.Process.Pid
	s.status.StartedAt = timePointer(startedAt)
	s.mu.Unlock()
	s.emitLog(fmt.Sprintf(
		"[TUN] sing-box process started (PID=%d), waiting for stable takeover",
		command.Process.Pid,
	))

	go s.pump(run, stdout, "stdout", staged)
	go s.pump(run, stderr, "stderr", staged)
	go s.waitProcess(run)

	timer := time.NewTimer(normalized.StartupTimeout)
	defer timer.Stop()
	readyTicker := time.NewTicker(40 * time.Millisecond)
	defer readyTicker.Stop()
	var readySince time.Time
	for {
		select {
		case <-timer.C:
			err := fmt.Errorf(
				"TUN interface %s did not become ready within %s",
				tunInterfaceName, normalized.StartupTimeout,
			)
			return s.failStartedRun(run, err)
		case <-readyTicker.C:
			if s.startupReady != nil && s.startupReady(staged.address) {
				if readySince.IsZero() {
					readySince = time.Now()
				}
				if time.Since(readySince) >= s.readyStableFor {
					return s.markRunning(run)
				}
			} else {
				readySince = time.Time{}
			}
		case <-run.done:
			status := s.Status()
			if status.LastError == "" {
				status.LastError = "sing-box exited during startup"
			}
			return status, errors.New(status.LastError)
		case <-ctx.Done():
			err := fmt.Errorf("activate TUN sidecar: %w", ctx.Err())
			return s.failStartedRun(run, err)
		}
	}
}

func (s *Supervisor) failStartedRun(run *sidecarRun, cause error) (Status, error) {
	run.intentional.Store(true)
	if detail := strings.TrimSpace(run.stderrSnapshot()); detail != "" &&
		!strings.Contains(cause.Error(), detail) {
		cause = fmt.Errorf("%w; last sing-box error: %s", cause, detail)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), cleanupTimeout+5*time.Second)
	stopErr := s.terminateRun(run, stopCtx)
	cancel()
	if stopErr != nil {
		cause = errors.Join(cause, fmt.Errorf("rollback failed TUN startup: %w", stopErr))
	}
	s.mu.Lock()
	if s.run == run {
		status := s.status
		status.State = StateFailed
		status.LastError = cause.Error()
		if stopErr == nil {
			status.PID = 0
			s.run = nil
		}
		s.status = status
	}
	status := s.status
	s.mu.Unlock()
	return status, cause
}

func (s *Supervisor) markRunning(run *sidecarRun) (Status, error) {
	s.mu.Lock()
	if s.run != run || s.status.State != StateStarting {
		status := s.status
		s.mu.Unlock()
		return status, errors.New("sing-box exited during startup")
	}
	s.status.State = StateRunning
	status := s.status
	s.mu.Unlock()
	s.emitLog("[TUN] sing-box is stable and owns TUN/WFP/routes")
	return status, nil
}

type stagedTun struct {
	address string
	secrets *strings.Replacer
}

func (staged stagedTun) redact(text string) string {
	if staged.secrets != nil {
		return staged.secrets.Replace(text)
	}
	return text
}

// Inspect the same staged bytes once, before even the check process can
// echo an outbound. Keep the replacement table local to this generation.
func inspectStagedConfig(cfg Config) (stagedTun, error) {
	data, err := os.ReadFile(cfg.ConfigPath)
	if err != nil {
		return stagedTun{}, fmt.Errorf("read staged TUN address: %w", err)
	}
	if cfg.ConfigSHA256 != "" && !strings.EqualFold(fileintegrity.SHA256Bytes(data), cfg.ConfigSHA256) {
		return stagedTun{}, errors.New("staged sing-box config SHA-256 digest mismatch")
	}
	var config struct {
		Inbounds []struct {
			Type    string   `json:"type"`
			Name    string   `json:"interface_name"`
			Address []string `json:"address"`
		} `json:"inbounds"`
		Outbounds []struct {
			Type     string `json:"type"`
			Tag      string `json:"tag"`
			Username string `json:"username"`
			Password string `json:"password"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return stagedTun{}, fmt.Errorf("parse staged TUN configuration: %w", err)
	}
	var secrets []string
	for _, out := range config.Outbounds {
		if out.Type != "socks" || !strings.HasPrefix(out.Tag, "remote_") {
			continue
		}
		for _, value := range []string{out.Username, out.Password} {
			if value != "" {
				secrets = append(secrets, value)
			}
		}
	}
	var staged stagedTun
	if len(secrets) > 0 {
		// A shorter username must not leave the suffix of a longer
		// credential visible when one happens to prefix the other.
		slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
		replacements := make([]string, 0, 2*len(secrets))
		for _, secret := range secrets {
			replacements = append(replacements, secret, "[redacted]")
		}
		staged.secrets = strings.NewReplacer(replacements...)
	}
	for _, inbound := range config.Inbounds {
		if inbound.Type != "tun" || inbound.Name != tunInterfaceName {
			continue
		}
		for _, value := range inbound.Address {
			host, _, err := net.ParseCIDR(value)
			if err == nil && host.To4() != nil {
				staged.address = host.String()
				return staged, nil
			}
		}
	}
	return stagedTun{}, errors.New("staged configuration has no IPv4 address for HypoMux-Tun")
}

func tunInterfaceWithExpectedAddress(expectedAddress string) (*net.Interface, bool) {
	device, err := net.InterfaceByName(tunInterfaceName)
	if err != nil || device.Flags&net.FlagUp == 0 {
		return nil, false
	}
	addresses, err := device.Addrs()
	if err != nil {
		return nil, false
	}
	for _, address := range addresses {
		value := address.String()
		host, _, splitErr := net.ParseCIDR(value)
		if splitErr == nil && host.String() == expectedAddress {
			return device, true
		}
	}
	return nil, false
}

func (s *Supervisor) Stop(ctx context.Context) (Status, error) {
	s.stopMu.Lock()
	defer s.stopMu.Unlock()

	s.mu.Lock()
	run := s.run
	if run == nil {
		s.status = Status{State: StateStopped}
		status := s.status
		s.mu.Unlock()
		return status, nil
	}
	run.intentional.Store(true)
	s.status.State = StateStopping
	s.mu.Unlock()

	err := s.terminateRun(run, ctx)
	s.mu.Lock()
	if err != nil {
		s.status.State = StateFailed
		s.status.LastError = err.Error()
	} else {
		s.run = nil
		s.status = Status{State: StateStopped}
	}
	status := s.status
	s.mu.Unlock()
	return status, err
}

func (s *Supervisor) validateConfig(ctx context.Context, config Config, staged stagedTun) error {
	checkCtx, cancel := context.WithTimeout(ctx, configCheckTimeout)
	defer cancel()
	command := s.command(
		checkCtx,
		config.Executable,
		"check",
		"--disable-color",
		"-c",
		config.ConfigPath,
	)
	command.Dir = filepath.Dir(config.Executable)
	s.configure(command)
	output := &tailBuffer{limit: 32 * 1024}
	command.Stdout = output
	command.Stderr = output
	err := command.Run()
	if err == nil {
		return nil
	}
	detail := output.String()
	if output.truncated && staged.secrets != nil {
		// The retained tail may start in the middle of a credential.
		_, detail, _ = strings.Cut(detail, "\n")
	}
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = err.Error()
	}
	return fmt.Errorf("sing-box configuration check failed: %s", staged.redact(detail))
}

func (s *Supervisor) waitProcess(run *sidecarRun) {
	err := run.command.Wait()
	close(run.exited)
	exitedAt := time.Now().UTC()
	exitCode := -1
	if run.command.ProcessState != nil {
		exitCode = run.command.ProcessState.ExitCode()
	}
	unexpected := !run.intentional.Load()
	status := Status{
		State:      StateStopping,
		Generation: run.generation,
		PID:        0,
		StartedAt:  timePointer(run.startedAt),
		ExitedAt:   timePointer(exitedAt),
		ExitCode:   intPointer(exitCode),
		ConfigPath: run.configPath,
	}
	if unexpected {
		status.State = StateFailed
		status.LastError = exitError(exitCode, err, run.stderrSnapshot())
	}

	s.mu.Lock()
	if s.run == run {
		s.status = status
	}
	s.mu.Unlock()

	if run.removeConfig != nil {
		run.removeConfig()
	}
	if err := s.cleanupRun(run, context.Background()); err != nil {
		status.State = StateFailed
		status.LastError = strings.TrimSpace(status.LastError + "\nTUN cleanup: " + err.Error())
	} else if !unexpected {
		status.State = StateStopped
	}
	// Publish final status and completion together. A canceled Stop can
	// leave this run in place while its asynchronous cleanup finishes.
	s.mu.Lock()
	if s.run == run {
		s.status = status
		if unexpected && run.cleanupErr == nil {
			s.run = nil
		}
	}
	close(run.done)
	s.mu.Unlock()
	if unexpected && !run.intentional.Load() {
		s.mu.Lock()
		handler := s.onUnexpected
		s.mu.Unlock()
		if handler != nil {
			handler(status)
		}
	}
}

func (r *sidecarRun) stderrSnapshot() string {
	r.stderrMu.Lock()
	defer r.stderrMu.Unlock()
	return r.lastStderr
}

func (s *Supervisor) terminateRun(
	run *sidecarRun,
	ctx context.Context,
) error {
	select {
	case <-run.done:
		if run.cleanupErr != nil {
			return s.cleanupRun(run, ctx)
		}
		return nil
	default:
	}
	// Keep the kill-on-close job alive until sing-box has saved its FakeIP
	// metadata and exited. Network cleanup is tracked separately by run.done.
	graceCtx, cancel := context.WithTimeout(ctx, s.stopGrace)
	exited := false
	select {
	case <-run.exited:
		exited = true
	default:
		if graceCtx.Err() == nil && run.command.Process != nil {
			if err := s.interrupt(graceCtx, run.command.Process); err == nil {
				select {
				case <-run.exited:
					exited = true
				case <-graceCtx.Done():
				}
			}
		}
	}
	cancel()
	if !exited {
		s.emitLog("[TUN] graceful stop unavailable or timed out; forcing termination (FakeIP mappings may be lost)")
	}
	if !exited && run.containment != nil {
		// Closing the job handle is what kills the process tree: the job is
		// created with JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE. cleanupRun closes it
		// again as an idempotent safety net and is the call that reports errors.
		_ = run.containment.Close()
	}
	if !exited && run.command.Process != nil {
		_ = run.command.Process.Kill()
	}
	select {
	case <-run.done:
	case <-ctx.Done():
		return fmt.Errorf("wait for sing-box stop: %w", ctx.Err())
	}
	if run.cleanupErr != nil {
		return fmt.Errorf("clean TUN state: %w", run.cleanupErr)
	}
	return nil
}

func (s *Supervisor) cleanupRun(
	run *sidecarRun,
	ctx context.Context,
) error {
	var networkErr, jobErr error
	if !run.networkClean {
		networkErr = s.cleanupWithTimeout(ctx)
		run.networkClean = networkErr == nil
	}
	if !run.jobClosed && run.containment != nil {
		jobErr = run.containment.Close()
		run.jobClosed = jobErr == nil
	}
	run.cleanupErr = errors.Join(networkErr, jobErr)
	return run.cleanupErr
}

func (s *Supervisor) cleanupWithTimeout(ctx context.Context) error {
	cleanupCtx, cancel := context.WithTimeout(ctx, cleanupTimeout)
	defer cancel()
	return s.cleanup(cleanupCtx)
}

func (s *Supervisor) pump(run *sidecarRun, stream io.Reader, name string, staged stagedTun) {
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 4096), maxLogLineBytes)
	for scanner.Scan() {
		text := strings.TrimSpace(staged.redact(scanner.Text()))
		if text == "" {
			continue
		}
		if name == "stderr" {
			run.stderrMu.Lock()
			run.lastStderr = text
			run.stderrMu.Unlock()
		}
		s.emitLog(fmt.Sprintf("[sing-box:%s] %s", name, text))
	}
	if err := scanner.Err(); err != nil {
		s.emitLog(fmt.Sprintf("[TUN] read sing-box %s: %v", name, err))
		_, _ = io.Copy(io.Discard, stream)
	}
}

func (s *Supervisor) failStart(err error) {
	now := time.Now().UTC()
	s.mu.Lock()
	s.status.State = StateFailed
	s.status.ExitedAt = timePointer(now)
	s.status.LastError = err.Error()
	s.mu.Unlock()
}

func exitError(exitCode int, waitErr error, stderr string) string {
	result := fmt.Sprintf("sing-box exited unexpectedly (code=%d)", exitCode)
	if stderr != "" {
		result += ": " + stderr
	} else if waitErr != nil {
		result += ": " + waitErr.Error()
	}
	return result
}

func (s *Supervisor) emitLog(message string) {
	s.mu.Lock()
	handler := s.onLog
	s.mu.Unlock()
	if handler != nil {
		handler(message)
	}
}

func normalizeConfig(config Config) (Config, error) {
	executable, err := filepath.Abs(strings.TrimSpace(config.Executable))
	if err != nil {
		return Config{}, fmt.Errorf("resolve sing-box executable: %w", err)
	}
	configPath, err := filepath.Abs(strings.TrimSpace(config.ConfigPath))
	if err != nil {
		return Config{}, fmt.Errorf("resolve sing-box config: %w", err)
	}
	if err := requireRegularFile(executable, "sing-box executable"); err != nil {
		return Config{}, err
	}
	if config.RequireProtectedConfig {
		if config.protected == nil {
			return Config{}, errors.New("missing authorized TUN configuration")
		}
	} else if err := requireRegularFile(configPath, "sing-box config"); err != nil {
		return Config{}, err
	}
	executableDigest := strings.TrimSpace(config.ExecutableSHA256)
	if executableDigest != "" {
		if err := fileintegrity.VerifySHA256(executable, executableDigest); err != nil {
			return Config{}, fmt.Errorf("verify trusted sing-box executable: %w", err)
		}
	}
	configDigest := strings.TrimSpace(config.ConfigSHA256)
	if configDigest != "" && !config.RequireProtectedConfig {
		if err := fileintegrity.VerifySHA256(configPath, configDigest); err != nil {
			return Config{}, fmt.Errorf("verify requested sing-box config: %w", err)
		}
	}
	timeout := config.StartupTimeout
	if timeout <= 0 {
		timeout = defaultStartupTimeout
	}
	if timeout < 100*time.Millisecond || timeout > 60*time.Second {
		return Config{}, errors.New("startup timeout must be between 100ms and 60s")
	}
	return Config{
		Executable:             filepath.Clean(executable),
		ExecutableSHA256:       executableDigest,
		ConfigPath:             filepath.Clean(configPath),
		ConfigSHA256:           configDigest,
		RequireProtectedConfig: config.RequireProtectedConfig,
		protected:              config.protected,
		StartupTimeout:         timeout,
	}, nil
}

func requireRegularFile(path string, label string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("%s is required", label)
	}
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s is unavailable: %w", label, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", label)
	}
	return nil
}

func timePointer(value time.Time) *time.Time {
	result := value
	return &result
}

func intPointer(value int) *int {
	result := value
	return &result
}

type tailBuffer struct {
	data      []byte
	limit     int
	truncated bool
}

func (b *tailBuffer) Write(payload []byte) (int, error) {
	if b.limit <= 0 {
		return len(payload), nil
	}
	b.data = append(b.data, payload...)
	if len(b.data) > b.limit {
		b.truncated = true
		b.data = append([]byte(nil), b.data[len(b.data)-b.limit:]...)
	}
	return len(payload), nil
}

func (b *tailBuffer) String() string {
	return string(b.data)
}
