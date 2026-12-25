package engineclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ProtocolVersion = 1
	MaxMessageBytes = 1024 * 1024
)

var ErrCoreProtocolIncompatible = errors.New("聚合核心协议版本不兼容")

type RemoteError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
}

func (e *RemoteError) Error() string {
	message := strings.TrimSpace(e.Message)
	if detail, ok := e.Details["message"].(string); ok {
		detail = strings.TrimSpace(detail)
		if detail != "" && detail != message {
			if message == "" {
				message = detail
			} else {
				message += ": " + detail
			}
		}
	}
	if e.Code == "" {
		return message
	}
	if message == "" {
		return e.Code
	}
	return e.Code + ": " + message
}

type response struct {
	Protocol int             `json:"protocol"`
	ID       string          `json:"id"`
	Result   json.RawMessage `json:"result"`
	Error    *RemoteError    `json:"error,omitempty"`
	Event    string          `json:"event,omitempty"`
	Sequence uint64          `json:"sequence,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
}

type Event struct {
	origin   *coreSession
	Name     string
	Sequence uint64
	Data     json.RawMessage
}

type LaunchAttempt struct {
	Source         string  `json:"source"`
	Stage          string  `json:"stage"`
	Result         string  `json:"result"`
	PID            int     `json:"pid,omitempty"`
	ServicePID     int     `json:"service_pid,omitempty"`
	DesktopSession *uint32 `json:"desktop_session,omitempty"`
	ConsoleSession *uint32 `json:"console_session,omitempty"`
	Fallback       string  `json:"fallback,omitempty"`
	Message        string  `json:"message,omitempty"`
}

type LaunchReport struct {
	Attempts []LaunchAttempt `json:"attempts"`
	Fallback bool            `json:"fallback"`
}

type Client struct {
	mu               sync.Mutex
	startGate        chan struct{}
	writeGate        chan struct{}
	session          *coreSession
	pending          map[string]chan response
	sequence         atomic.Uint64
	path             string
	hello            Hello
	normalLauncher   coreLauncher
	elevatedLauncher coreLauncher
	events           chan Event
	logs             chan Event
	lost             chan struct{}
	done             chan struct{}
	closed           atomic.Bool
	lastLaunch       LaunchReport
}

type Hello struct {
	GameMode             bool                `json:"game_mode,omitempty"`
	LocalPolicy          bool                `json:"local_policy,omitempty"`
	Engine               string              `json:"engine"`
	EngineVersion        string              `json:"engine_version"`
	Commit               string              `json:"commit"`
	ProtocolVersion      int                 `json:"protocol_version"`
	SchedulingStrategies []string            `json:"scheduling_strategies"`
	Capabilities         []string            `json:"capabilities"`
	Modes                []string            `json:"modes"`
	ModeFeatures         map[string][]string `json:"mode_features"`
	Elevated             bool                `json:"elevated"`
	PID                  int                 `json:"pid"`
	Launcher             string              `json:"-"`
	Fallback             bool                `json:"-"`
}

func New() *Client {
	return newClient(stdioLauncher{}, newPrivilegedLauncher())
}

func newClient(normal, elevated coreLauncher) *Client {
	return &Client{
		pending:          map[string]chan response{},
		startGate:        make(chan struct{}, 1),
		writeGate:        make(chan struct{}, 1),
		normalLauncher:   normal,
		elevatedLauncher: elevated,
		events:           make(chan Event, 64),
		logs:             make(chan Event, 64),
		lost:             make(chan struct{}, 1),
		done:             make(chan struct{}),
	}
}

func (c *Client) Events() <-chan Event {
	return c.events
}

// Logs have a separate budget so high volume diagnostics cannot evict a
// recovery notification. Queued events are rechecked at consumption time.
func (c *Client) Logs() <-chan Event { return c.logs }

func (c *Client) Current(event Event) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return event.origin != nil && c.session == event.origin
}

// Disconnected is an edge-triggered hint. A consumer must check Hello again
// after acquiring its lifecycle gate. A replacement session may already exist.
func (c *Client) Disconnected() <-chan struct{} { return c.lost }
func (c *Client) signalDisconnect() {
	select {
	case c.lost <- struct{}{}:
	default:
	}
}

// Done closes when the client is permanently shut down. Event consumers
// select on it so they can exit even though events itself is never closed
// (readLoop goroutines from old sessions may still try to deliver to it).
func (c *Client) Done() <-chan struct{} {
	return c.done
}

// Close permanently shuts the client down and unblocks event consumers.
// Kill alone is not terminal because the client is reused across Core
// restarts (engine stop/start, privilege switching, WFP repair).
func (c *Client) Close() {
	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return
	}
	// Set under the session lock so shutdown is mutually exclusive with
	// negotiateSession's registration: either Kill below tears down a
	// just-registered session, or the registration observes the flag and
	// terminates the freshly launched Core itself.
	c.closed.Store(true)
	c.mu.Unlock()
	c.Kill()
	close(c.done)
}

func (c *Client) ExecutablePath() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.path
}

func (c *Client) Hello() Hello {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hello
}

func (c *Client) LastLaunchReport() LaunchReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	report := c.lastLaunch
	report.Attempts = append([]LaunchAttempt(nil), report.Attempts...)
	return report
}

func (c *Client) Ensure(ctx context.Context) (Hello, error) {
	return c.ensure(ctx, false)
}

// EnsureElevated starts or reuses an authenticated elevated Core. This
// operation never changes the privilege level of the desktop process.
func (c *Client) EnsureElevated(ctx context.Context) (Hello, error) {
	return c.ensure(ctx, true)
}

func (c *Client) ensure(ctx context.Context, requireElevated bool) (Hello, error) {
	if c.closed.Load() {
		return Hello{}, errors.New("聚合核心客户端已关闭")
	}
	select {
	case c.startGate <- struct{}{}:
		defer func() { <-c.startGate }()
	case <-ctx.Done():
		return Hello{}, fmt.Errorf("等待聚合核心启动事务超时：%w", ctx.Err())
	}

	c.mu.Lock()
	if c.closed.Load() {
		c.mu.Unlock()
		return Hello{}, errors.New("聚合核心客户端已关闭")
	}
	active := c.session != nil
	hello := c.hello
	c.mu.Unlock()
	if active && hello.ProtocolVersion == ProtocolVersion && (!requireElevated || hello.Elevated) {
		return hello, nil
	}
	if active {
		c.killCurrent(errors.New("正在切换聚合核心权限级别"))
	}
	c.resetLaunchReport()

	path, err := ResolveExecutable()
	if err != nil {
		c.recordLaunchAttempt(LaunchAttempt{Source: "resolver", Stage: "resolve", Result: "failed", Message: err.Error()})
		return Hello{}, err
	}
	launcher := c.normalLauncher
	if requireElevated {
		launcher = c.elevatedLauncher
	}
	session, err := launcher.Launch(ctx, path)
	if err != nil {
		c.recordLaunchAttempt(LaunchAttempt{
			Source: string(launcherSource(launcher)), Stage: "launch", Result: "failed", Message: err.Error(),
		})
		return Hello{}, err
	}
	c.recordSessionAttempt(session, "transport", "connected", "")

	negotiated, negotiateErr := c.negotiateSession(ctx, path, session, requireElevated)
	if negotiateErr == nil {
		c.recordSessionAttempt(session, "handshake", "connected", "")
		return negotiated, nil
	}
	c.recordSessionAttempt(session, "handshake", "failed", negotiateErr.Error())

	if requireElevated && !c.closed.Load() && ctx.Err() == nil {
		if fallbackLauncher, ok := launcher.(postHandshakeFallbackLauncher); ok {
			fallbackSession, attempted, fallbackErr := fallbackLauncher.FallbackAfterHandshake(
				ctx, path, session, negotiateErr,
			)
			if attempted {
				c.markLaunchFallback()
				if fallbackErr != nil {
					c.recordLaunchAttempt(LaunchAttempt{
						Source: string(coreSourceRunAs), Stage: "launch", Result: "failed", Message: fallbackErr.Error(),
					})
					return Hello{}, fmt.Errorf("%v；UAC 兼容启动失败：%w", negotiateErr, fallbackErr)
				}
				c.recordSessionAttempt(fallbackSession, "transport", "connected", "")
				fallbackHello, fallbackNegotiateErr := c.negotiateSession(
					ctx, path, fallbackSession, requireElevated,
				)
				if fallbackNegotiateErr != nil {
					c.recordSessionAttempt(fallbackSession, "handshake", "failed", fallbackNegotiateErr.Error())
					return Hello{}, fmt.Errorf("%v；UAC 兼容核心协议协商失败：%w", negotiateErr, fallbackNegotiateErr)
				}
				c.recordSessionAttempt(fallbackSession, "handshake", "connected", "")
				return fallbackHello, nil
			}
		}
	}
	return Hello{}, negotiateErr
}

func (c *Client) negotiateSession(
	ctx context.Context,
	path string,
	session *coreSession,
	requireElevated bool,
) (Hello, error) {
	if session == nil || session.reader == nil || session.writer == nil || session.process == nil {
		return Hello{}, errors.New("聚合核心启动器返回了无效通信会话")
	}

	c.mu.Lock()
	if c.closed.Load() {
		// Close ran while the launcher was in flight. Kill cannot have seen
		// this session yet, so terminate the new Core here.
		c.mu.Unlock()
		session.discard()
		return Hello{}, errors.New("聚合核心客户端已关闭")
	}
	if c.session != nil {
		c.mu.Unlock()
		session.discard()
		return Hello{}, errors.New("聚合核心已由另一启动请求连接")
	}
	session.exited = make(chan struct{})
	c.session = session
	c.path = path
	c.pending = map[string]chan response{}
	c.hello = Hello{}
	c.mu.Unlock()

	go c.readLoop(session)
	go func() {
		defer close(session.exited)
		_ = session.process.Wait()
		c.failSession(session, errors.New("聚合核心进程已退出"))
	}()

	var negotiated Hello
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.Request(requestCtx, "engine.hello", nil, &negotiated); err != nil {
		c.killCurrent(fmt.Errorf("聚合核心协议协商失败：%w", err))
		return Hello{}, fmt.Errorf("聚合核心协议协商失败：%w", err)
	}
	if negotiated.ProtocolVersion != ProtocolVersion {
		c.killCurrent(errors.New("聚合核心协议版本不兼容"))
		return Hello{}, fmt.Errorf("%w：%d", ErrCoreProtocolIncompatible, negotiated.ProtocolVersion)
	}
	if requireElevated && !negotiated.Elevated {
		c.killCurrent(errors.New("独立聚合核心未获得管理员权限"))
		return Hello{}, errors.New("独立聚合核心未获得管理员权限；TUN 启动已取消")
	}
	c.mu.Lock()
	if c.session != session || c.closed.Load() {
		c.mu.Unlock()
		return Hello{}, errors.New("聚合核心在协议协商期间已断开")
	}
	negotiated.Launcher = string(session.source)
	negotiated.Fallback = session.fallback != ""
	c.hello = negotiated
	c.mu.Unlock()
	return negotiated, nil
}

func launcherSource(launcher coreLauncher) coreSessionSource {
	switch launcher.(type) {
	case stdioLauncher, *stdioLauncher:
		return coreSourceStdio
	case serviceFirstLauncher, *serviceFirstLauncher:
		return coreSourceService
	default:
		return coreSourceUnknown
	}
}

func (c *Client) resetLaunchReport() {
	c.mu.Lock()
	c.lastLaunch = LaunchReport{}
	c.mu.Unlock()
}

func (c *Client) markLaunchFallback() {
	c.mu.Lock()
	c.lastLaunch.Fallback = true
	c.mu.Unlock()
}

func (c *Client) recordSessionAttempt(session *coreSession, stage, result, message string) {
	if session == nil {
		return
	}
	pid := 0
	if session.process != nil {
		pid = session.process.PID()
	}
	c.recordLaunchAttempt(LaunchAttempt{
		Source: string(session.source), Stage: stage, Result: result,
		PID: pid, ServicePID: session.details.ServicePID,
		DesktopSession: session.details.DesktopSession, ConsoleSession: session.details.ConsoleSession,
		Fallback: session.fallback, Message: message,
	})
	if session.fallback != "" {
		c.markLaunchFallback()
	}
}

func (c *Client) recordLaunchAttempt(attempt LaunchAttempt) {
	c.mu.Lock()
	c.lastLaunch.Attempts = append(c.lastLaunch.Attempts, attempt)
	c.mu.Unlock()
}

func (c *Client) Request(ctx context.Context, method string, params any, target any) error {
	return c.request(ctx, nil, method, params, target)
}

func (c *Client) request(ctx context.Context, expected *coreSession, method string, params any, target any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(method) == "" {
		return errors.New("核心方法不能为空")
	}
	id := fmt.Sprintf("agent-%d", c.sequence.Add(1))
	request := map[string]any{
		"protocol": ProtocolVersion,
		"id":       id,
		"method":   method,
	}
	if params != nil {
		request["params"] = params
	}
	data, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("序列化核心请求失败：%w", err)
	}
	if len(data) > MaxMessageBytes {
		return errors.New("核心请求超过 1 MiB 限制")
	}
	reply := make(chan response, 1)
	c.mu.Lock()
	if c.session == nil || c.session.writer == nil || (expected != nil && c.session != expected) {
		c.mu.Unlock()
		return errors.New("聚合核心未连接")
	}
	active := c.session
	writer := active.writer
	c.pending[id] = reply
	c.mu.Unlock()

	select {
	case c.writeGate <- struct{}{}:
	case <-ctx.Done():
		c.removePending(id)
		return fmt.Errorf("等待发送核心请求超时：%w", ctx.Err())
	}
	if err := ctx.Err(); err != nil {
		<-c.writeGate
		c.removePending(id)
		return err
	}
	writeResult := make(chan error, 1)
	go func() {
		_, writeErr := writer.Write(append(data, '\n'))
		writeResult <- writeErr
	}()
	var writeErr error
	select {
	case writeErr = <-writeResult:
		<-c.writeGate
	case <-ctx.Done():
		// Closing the transport interrupts a blocked named-pipe/stdio write and
		// prevents one wedged Core session from freezing every future request.
		c.killSession(active, fmt.Errorf("发送核心请求超时：%w", ctx.Err()))
		// The old writer belongs to the killed session. Releasing the gate lets
		// a newly negotiated session recover even if a broken OS transport never
		// wakes the abandoned write goroutine.
		<-c.writeGate
		return fmt.Errorf("发送核心请求超时：%w", ctx.Err())
	}
	if writeErr != nil {
		c.removePending(id)
		return fmt.Errorf("发送核心请求失败：%w", writeErr)
	}

	select {
	case <-ctx.Done():
		c.removePending(id)
		return fmt.Errorf("等待核心响应超时：%w", ctx.Err())
	case result := <-reply:
		if result.Error != nil {
			return result.Error
		}
		if target == nil || len(result.Result) == 0 {
			return nil
		}
		if err := json.Unmarshal(result.Result, target); err != nil {
			return fmt.Errorf("解析核心响应失败：%w", err)
		}
		return nil
	}
}

func (c *Client) Shutdown(ctx context.Context) {
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	if session == nil {
		return
	}
	// An acknowledgement precedes Core's final event, resource cleanup and
	// process exit. EOF can also arrive before Wait releases the executable.
	// Keep the original session even when another launcher replaces it.
	if err := c.request(ctx, session, "host.shutdown", nil, nil); err == nil && session.waitForExit(ctx) {
		return
	}
	c.killSession(session, errors.New("聚合核心连接已关闭"))
	session.waitForExit(ctx)
}

func (s *coreSession) waitForExit(ctx context.Context) bool {
	if s.exited == nil {
		return false
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-s.exited:
		return true
	case <-ctx.Done():
	case <-timer.C:
	}
	return false
}

func (c *Client) Kill() {
	c.killCurrent(errors.New("聚合核心连接已关闭"))
}

func (c *Client) killCurrent(reason error) {
	c.killSession(nil, reason)
}

func (c *Client) killSession(expected *coreSession, reason error) {
	c.mu.Lock()
	if expected != nil && c.session != expected {
		c.mu.Unlock()
		return
	}
	session := c.session
	c.session = nil
	c.path = ""
	c.hello = Hello{}
	pending := c.pending
	c.pending = map[string]chan response{}
	c.mu.Unlock()
	if session != nil {
		c.signalDisconnect()
		_ = session.closeTransport()
		_ = session.process.Kill()
	}
	failReplies(pending, reason)
}

func (c *Client) readLoop(session *coreSession) {
	scanner := bufio.NewScanner(session.reader)
	scanner.Buffer(make([]byte, 64*1024), MaxMessageBytes)
	for scanner.Scan() {
		var message response
		if json.Unmarshal(scanner.Bytes(), &message) != nil {
			continue
		}
		if message.Event != "" {
			event := Event{origin: session, Name: message.Event, Sequence: message.Sequence, Data: message.Data}
			if !c.Current(event) {
				return
			}
			queue := c.events
			if message.Event == "log.record" {
				queue = c.logs
			}
			select {
			case queue <- event:
			default:
			}
			continue
		}
		if message.ID == "" {
			continue
		}
		c.mu.Lock()
		if c.session != session {
			c.mu.Unlock()
			return
		}
		reply := c.pending[message.ID]
		delete(c.pending, message.ID)
		c.mu.Unlock()
		if reply != nil {
			reply <- message
		}
	}
	c.failSession(session, errors.New("聚合核心输出已关闭"))
}

func (c *Client) failSession(session *coreSession, reason error) {
	c.mu.Lock()
	if c.session != session {
		c.mu.Unlock()
		return
	}
	c.session = nil
	c.path = ""
	c.hello = Hello{}
	pending := c.pending
	c.pending = map[string]chan response{}
	c.mu.Unlock()
	c.signalDisconnect()
	_ = session.closeTransport()
	failReplies(pending, reason)
}

func (c *Client) removePending(id string) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func failReplies(pending map[string]chan response, reason error) {
	for _, reply := range pending {
		reply <- response{Error: &RemoteError{Code: "disconnected", Message: reason.Error()}}
	}
}

func (s *coreSession) closeTransport() error {
	if s == nil || s.close == nil {
		return nil
	}
	s.closeMu.Do(func() {
		s.closeErr = s.close()
	})
	return s.closeErr
}

func ResolveExecutable() (string, error) {
	candidates := make([]string, 0, 16)
	if configured := os.Getenv("HYPOMUX_ENGINE_PATH"); configured != "" {
		candidates = append(candidates, os.ExpandEnv(configured))
	}
	if executable, err := os.Executable(); err == nil {
		root := filepath.Dir(executable)
		candidates = append(candidates,
			filepath.Join(root, "bin", "hypomux-engine.exe"),
			filepath.Join(root, "hypomux-engine.exe"),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		for current, count := cwd, 0; count < 6; count++ {
			candidates = append(candidates,
				filepath.Join(current, "hypomux-engine.exe"),
				filepath.Join(current, "bin", "hypomux-engine.exe"),
				filepath.Join(current, "dist", "hypomux-engine.exe"),
			)
			parent := filepath.Dir(current)
			if parent == current {
				break
			}
			current = parent
		}
	}
	seen := map[string]struct{}{}
	for _, candidate := range candidates {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		key := strings.ToLower(absolute)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		if info, err := os.Stat(absolute); err == nil && !info.IsDir() {
			return absolute, nil
		}
	}
	return "", errors.New("未找到 hypomux-engine.exe；可设置 HYPOMUX_ENGINE_PATH")
}
