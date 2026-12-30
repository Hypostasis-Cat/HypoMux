package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	api "github.com/Hypostasis-Cat/HypoMux/engine/internal/api/v1"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/diagnostic"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/dns"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/protocol"
	engineRuntime "github.com/Hypostasis-Cat/HypoMux/engine/internal/runtime"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/tun"
)

type Metadata struct {
	Name                string
	Version             string
	Commit              string
	TunExecutable       string
	TunExecutableSHA256 string
	TunClientSID        string // From the authenticated Windows process token, never the RPC.
}

type Server struct {
	input          io.Reader
	encoder        *json.Encoder
	metadata       Metadata
	identity       platform.Identity
	core           *control.Controller
	startedAt      time.Time
	started        time.Time
	writeMu        sync.Mutex
	eventSeq       uint64
	background     sync.WaitGroup
	inspectSharing func(context.Context) (platform.SharingSnapshot, error)
	inspectWFP     func(bool) (platform.WFPStatus, error)
}

func New(input io.Reader, output io.Writer, metadata Metadata) *Server {
	now := time.Now()
	server := &Server{
		input:          input,
		encoder:        json.NewEncoder(output),
		metadata:       metadata,
		identity:       platform.CurrentIdentity(),
		startedAt:      now.UTC(),
		started:        now,
		inspectSharing: platform.InspectSharing,
		inspectWFP:     platform.InspectWFP,
	}
	server.core = server.newController(nil)
	return server
}

func (s *Server) newController(sidecar control.TunController) *control.Controller {
	return control.New(sidecar, control.Events{
		TunLog: s.handleTunLog,
		TunExit: func(status tun.Status, state engineRuntime.Snapshot) {
			_ = s.emitEvent(api.EventTunStateChanged, status)
			_ = s.emitEvent(api.EventEngineStateChanged, state)
		},
		DNSFallback: s.handleDNSFallback,
		ConnectFailure: func(message string) {
			_ = s.emitEvent(api.EventLogRecord, api.LogRecordData{Component: "proxy", Message: message})
		},
	})
}

// Run serves protocol-v1 requests as newline-delimited JSON. Standard output is
// reserved for protocol messages; callers must send human-readable logs to
// standard error.
func (s *Server) Run(ctx context.Context) (runErr error) {
	defer func() {
		if _, err := s.core.Stop(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("release engine on host exit: %w", err))
		}
	}()
	// A service context can outlive many client sessions. Give the reader its
	// own lifetime so every Run exit also releases queued request delivery.
	ctx, cancel := context.WithCancel(ctx)
	scanner := bufio.NewScanner(s.input)
	scanner.Buffer(make([]byte, 64*1024), protocol.MaxMessageBytes)

	// scanner.Scan 会阻塞在对端的下一次写入/关闭上，放在独立 goroutine 里
	// 才能让 ctx 取消（如信号退出）立即结束 Run，而不是等到输入流关闭。
	lines := make(chan []byte)
	scanErr := make(chan error, 1)
	go func() {
		for scanner.Scan() {
			line := append([]byte(nil), scanner.Bytes()...)
			select {
			case lines <- line:
			case <-ctx.Done():
				return
			}
		}
		scanErr <- scanner.Err()
		close(lines)
	}()

	// Cancel before closing: the reader may be waiting either on lines or in
	// Scan. Do both on normal shutdown and errors, not only service cancellation.
	defer func() {
		cancel()
		if closer, ok := s.input.(io.Closer); ok {
			_ = closer.Close()
		}
		s.background.Wait()
	}()

	for {
		var raw []byte
		select {
		case <-ctx.Done():
			return ctx.Err()
		case received, ok := <-lines:
			if !ok {
				if err := <-scanErr; err != nil {
					return fmt.Errorf("read request: %w", err)
				}
				return nil
			}
			raw = received
		}

		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		if isSlowReadOnlyRequest(line) {
			// Windows ICS enumeration may take tens of seconds. Answer it out of
			// order (responses carry their id) instead of stalling every other
			// request behind it; it changes no runtime or TUN state.
			s.background.Add(1)
			go func() {
				defer s.background.Done()
				response, _ := s.handle(ctx, line)
				_ = s.writeMessage(response)
			}()
			continue
		}

		stateBefore := s.core.Snapshot()
		tunBefore := s.core.TunStatus()
		response, shutdown := s.handle(ctx, line)
		if err := s.writeMessage(response); err != nil {
			return fmt.Errorf("write response: %w", err)
		}
		stateAfter := s.core.Snapshot()
		if stateAfter.Sequence != stateBefore.Sequence {
			if err := s.emitEvent(api.EventEngineStateChanged, stateAfter); err != nil {
				return fmt.Errorf("write state event: %w", err)
			}
		}
		tunAfter := s.core.TunStatus()
		if tunAfter.State != tunBefore.State || tunAfter.PID != tunBefore.PID {
			if err := s.emitEvent(api.EventTunStateChanged, tunAfter); err != nil {
				return fmt.Errorf("write TUN state event: %w", err)
			}
		}
		if shutdown {
			if err := s.emitEvent(api.EventHostExiting, api.HostExitingData{
				Reason: "requested",
			}); err != nil {
				return fmt.Errorf("write shutdown event: %w", err)
			}
			return nil
		}
	}
}

func isSlowReadOnlyRequest(line []byte) bool {
	var request struct {
		Method string `json:"method"`
	}
	return json.Unmarshal(line, &request) == nil && request.Method == api.MethodHotspotInspect
}

func (s *Server) handle(ctx context.Context, line []byte) (protocol.Response, bool) {
	var request protocol.Request
	decoder := json.NewDecoder(bytes.NewReader(line))
	if err := decoder.Decode(&request); err != nil {
		return protocol.Failure("", "invalid_json", "request is not valid JSON", nil), false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return protocol.Failure(request.ID, "invalid_json", "request contains trailing JSON", nil), false
	}
	if request.Protocol != protocol.Version {
		return protocol.Failure(
			request.ID,
			"unsupported_protocol",
			"unsupported protocol version",
			map[string]any{"supported": []int{protocol.Version}},
		), false
	}
	if strings.TrimSpace(request.ID) == "" {
		return protocol.Failure("", "invalid_request", "request id is required", nil), false
	}
	if strings.TrimSpace(request.Method) == "" {
		return protocol.Failure(request.ID, "invalid_request", "request method is required", nil), false
	}

	switch request.Method {
	case api.MethodEngineHello:
		return protocol.Result(request.ID, s.hello()), false
	case api.MethodEngineStatus:
		return protocol.Result(request.ID, s.status()), false
	case api.MethodEngineScheduling:
		return s.updateScheduling(request), false
	case api.MethodEngineStart:
		return s.startProxy(request), false
	case api.MethodEngineStop:
		return s.stopProxy(request.ID), false
	case api.MethodSteamCDNConfigure:
		return s.configureSteamCDN(request), false
	case api.MethodDomainQuarantineUpdate:
		return s.updateDomainQuarantines(request), false
	case api.MethodEngineTelemetry:
		return s.proxyTelemetry(request), false
	case api.MethodTunActivate:
		return s.activateTun(ctx, request), false
	case api.MethodTunStatus:
		return protocol.Result(request.ID, s.core.TunStatus()), false
	case api.MethodTunDeactivate:
		return s.deactivateTun(ctx, request.ID), false
	case api.MethodDNSResolve:
		return s.resolveDNS(ctx, request), false
	case api.MethodDNSStatus:
		return s.dnsStatus(request.ID), false
	case api.MethodDNSDoHRelay:
		return s.dnsDoHRelay(request), false
	case api.MethodHealthCheck:
		return protocol.Result(request.ID, api.HealthResult{
			OK:           true,
			State:        s.core.Snapshot().State,
			HostUptimeMS: s.uptimeMilliseconds(),
		}), false
	case api.MethodDiagnosticRun:
		var params api.DiagnosticRunParams
		if len(request.Params) > 0 {
			if err := json.Unmarshal(request.Params, &params); err != nil {
				return protocol.Failure(request.ID, "invalid_params", "diagnostic params are not valid JSON", nil), false
			}
		}
		result := diagnostic.Run(ctx, params.Config())
		return protocol.Result(request.ID, result), false
	case api.MethodMTUSet:
		if !s.identity.Elevated {
			return protocol.Failure(request.ID, "elevation_required", "修改 MTU 需要管理员 Core", nil), false
		}
		if !s.core.Idle() {
			return protocol.Failure(request.ID, "engine_running", "请先停止网络服务", nil), false
		}
		var params platform.MTUChange
		if err := json.Unmarshal(request.Params, &params); err != nil {
			return protocol.Failure(request.ID, "invalid_params", err.Error(), nil), false
		}
		if err := params.Validate(); err != nil {
			return protocol.Failure(request.ID, "invalid_params", err.Error(), nil), false
		}
		if err := platform.SetMTU(ctx, params); err != nil {
			return protocol.Failure(request.ID, "mtu_failed", err.Error(), nil), false
		}
		return protocol.Result(request.ID, map[string]any{"current": params.Value}), false
	case api.MethodHotspotInspect:
		if !s.identity.Elevated {
			return protocol.Failure(request.ID, "elevation_required", "共享状态检查需要管理员 Core，请重新启动 TUN", nil), false
		}
		result, err := s.inspectSharing(ctx)
		if err != nil {
			return protocol.Failure(request.ID, "hotspot_inspection_failed", err.Error(), nil), false
		}
		return protocol.Result(request.ID, result), false
	case api.MethodWFPInspect:
		var params api.WFPInspectParams
		if len(request.Params) > 0 {
			if err := json.Unmarshal(request.Params, &params); err != nil {
				return protocol.Failure(request.ID, "invalid_params", "WFP params are not valid JSON", nil), false
			}
		}
		if params.Repair && !s.core.Idle() {
			return protocol.Failure(request.ID, "engine_running", "请先停止网络服务", nil), false
		}
		result, err := s.inspectWFP(params.Repair)
		if err != nil {
			code := "wfp_unavailable"
			if params.Repair && !s.identity.Elevated {
				code = "elevation_required"
			}
			return protocol.Failure(request.ID, code, err.Error(), map[string]any{
				"status": result,
			}), false
		}
		return protocol.Result(request.ID, result), false
	case api.MethodHostShutdown:
		if response := s.stopProxy(request.ID); response.Error != nil {
			return response, false
		}
		return protocol.Result(request.ID, api.ShutdownResult{Accepted: true}), true
	default:
		return protocol.Failure(
			request.ID,
			"method_not_found",
			"unknown method",
			map[string]any{"method": request.Method},
		), false
	}
}

func (s *Server) hello() api.HelloResult {
	return api.NewHelloResult(
		s.metadata.Name,
		s.metadata.Version,
		s.metadata.Commit,
		s.identity.ProcessID,
		s.identity.Elevated,
		s.startedAt,
	)
}

func (s *Server) status() api.StatusResult {
	current := s.core.Status()
	result := api.StatusResult{
		Engine: current.Engine, HostUptimeMS: s.uptimeMilliseconds(),
		CleanupPending: current.CleanupPending,
	}
	if current.Mode != "" {
		result.Proxy = &api.ProxyStatus{
			Mode:      current.Mode,
			Running:   current.Running,
			Endpoints: current.Endpoints,
			Telemetry: current.Telemetry,
		}
	}
	if current.Tun.State != tun.StateStopped {
		result.Tun = &current.Tun
	}
	return result
}

func (s *Server) startProxy(request protocol.Request) protocol.Response {
	if !s.core.Idle() {
		return protocol.Failure(request.ID, "invalid_state", "engine must finish stopping before it can start", map[string]any{"state": s.core.Snapshot().State})
	}
	var params api.EngineStartParams
	if err := json.Unmarshal(request.Params, &params); err != nil {
		return protocol.Failure(request.ID, "invalid_params", "engine start params are not valid JSON", nil)
	}
	mode := params.Mode
	if mode == "" {
		mode = "proxy"
	}
	if mode != "proxy" && mode != "tun_tcp_pool" {
		return protocol.Failure(
			request.ID,
			"unsupported_mode",
			"unsupported engine mode",
			map[string]any{"mode": params.Mode},
		)
	}
	if mode == "proxy" && len(params.Channels) != 0 {
		return protocol.Failure(
			request.ID,
			"invalid_params",
			"proxy mode cannot configure TUN channels",
			nil,
		)
	}
	if mode == "tun_tcp_pool" && len(params.Channels) == 0 {
		return protocol.Failure(
			request.ID,
			"invalid_params",
			"tun_tcp_pool mode requires channels",
			nil,
		)
	}
	run, err := s.core.Start(params.ProxyConfig())
	if errors.Is(err, control.ErrInvalidState) {
		return protocol.Failure(request.ID, "invalid_state", err.Error(), nil)
	}
	if err != nil {
		return protocol.Failure(request.ID, "start_failed", "could not start proxy engine", map[string]any{"message": err.Error()})
	}
	return protocol.Result(request.ID, api.EngineStartResult{
		State:     run.State,
		StartedAt: run.StartedAt,
		Mode:      mode,
		Endpoints: run.Endpoints,
	})
}

func (s *Server) stopProxy(requestID string) protocol.Response {
	accepted, err := s.core.Stop()
	if errors.Is(err, control.ErrInvalidState) {
		return protocol.Failure(requestID, "invalid_state", err.Error(), map[string]any{"state": s.core.Snapshot().State})
	}
	if err != nil {
		return protocol.Failure(requestID, "stop_failed", "could not stop engine transaction", map[string]any{"message": err.Error()})
	}
	return protocol.Result(requestID, api.EngineStopResult{Accepted: accepted, State: s.core.Snapshot()})
}

func (s *Server) proxyTelemetry(request protocol.Request) protocol.Response {
	pool := s.core.Proxy()
	if pool == nil {
		return protocol.Failure(request.ID, "invalid_state", "proxy engine is not running", nil)
	}
	var params api.EngineTelemetryParams
	if len(request.Params) > 0 {
		if err := json.Unmarshal(request.Params, &params); err != nil {
			return protocol.Failure(request.ID, "invalid_params", "telemetry params are not valid JSON", nil)
		}
	}
	return protocol.Result(request.ID, pool.Snapshot(params.IncludeConnections))
}

func (s *Server) resolveDNS(ctx context.Context, request protocol.Request) protocol.Response {
	pool := s.core.Proxy()
	if pool == nil {
		return protocol.Failure(request.ID, "invalid_state", "proxy engine is not running", nil)
	}
	var params api.DNSResolveParams
	if err := json.Unmarshal(request.Params, &params); err != nil {
		return protocol.Failure(request.ID, "invalid_params", "DNS params are not valid JSON", nil)
	}
	// Bound diagnostic lookups on the Core side as well: the RPC loop is
	// serial, so a client-only timeout would still stall the next DNS target.
	if params.TimeoutMS > 0 {
		timeout := min(params.TimeoutMS, 30000)
		lookupCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
		defer cancel()
		ctx = lookupCtx
	}
	result, err := pool.ResolveDNS(ctx, params.Domain, params.Adapter, params.RecordType, params.Bootstrap)
	if err != nil {
		return protocol.Failure(
			request.ID,
			"dns_failed",
			"DNS resolution failed",
			map[string]any{"message": err.Error()},
		)
	}
	return protocol.Result(request.ID, result)
}

func (s *Server) dnsDoHRelay(request protocol.Request) protocol.Response {
	pool := s.core.Proxy()
	if pool == nil {
		return protocol.Failure(request.ID, "invalid_state", "proxy engine is not running", nil)
	}
	var params api.DNSDoHRelayParams
	if err := json.Unmarshal(request.Params, &params); err != nil {
		return protocol.Failure(request.ID, "invalid_params", "invalid DoH relay params", nil)
	}
	address, err := pool.StartDNSDoHRelay(params.Adapter, params.Endpoint)
	if err != nil {
		return protocol.Failure(request.ID, "dns_failed", err.Error(), nil)
	}
	return protocol.Result(request.ID, api.DNSDoHRelayResult{Address: address})
}

func (s *Server) dnsStatus(requestID string) protocol.Response {
	pool := s.core.Proxy()
	if pool == nil {
		return protocol.Failure(requestID, "invalid_state", "proxy engine is not running", nil)
	}
	status, ok := pool.DNSStatus()
	if !ok {
		return protocol.Failure(requestID, "invalid_state", "proxy engine is not running", nil)
	}
	return protocol.Result(requestID, status)
}

func (s *Server) handleDNSFallback(event dns.FallbackEvent) {
	_ = s.emitEvent(api.EventDNSFallbackRequired, api.DNSFallbackRequiredData{
		Adapter: event.Adapter,
		Policy:  event.Policy,
		Reason:  event.Reason,
	})
}

func (s *Server) activateTun(
	ctx context.Context,
	request protocol.Request,
) protocol.Response {
	if !s.core.ReadyForTun() {
		return protocol.Failure(
			request.ID,
			"invalid_state",
			"TUN activation requires a running tun_tcp_pool",
			nil,
		)
	}
	var params api.TunActivateParams
	if err := json.Unmarshal(request.Params, &params); err != nil {
		return protocol.Failure(
			request.ID,
			"invalid_params",
			"TUN activation params are not valid JSON",
			nil,
		)
	}
	primaryConfig, err := s.authorizeTunConfig(params.Config())
	if err != nil {
		return protocol.Failure(
			request.ID,
			"security_policy_rejected",
			"TUN configuration is not authorized by the Core security policy",
			map[string]any{"message": err.Error()},
		)
	}
	var fallbackConfig tun.Config
	if strings.TrimSpace(params.IPv4FallbackConfigPath) != "" {
		fallbackConfig, err = s.authorizeTunConfig(params.IPv4FallbackConfig())
		if err != nil {
			return protocol.Failure(
				request.ID,
				"security_policy_rejected",
				"TUN fallback configuration is not authorized by the Core security policy",
				map[string]any{"message": err.Error()},
			)
		}
	}
	if params.StrictRoute && !s.identity.Elevated {
		return protocol.Failure(request.ID, "elevation_required", "strict-route WFP DNS exemption requires an elevated Core", nil)
	}
	result, err := s.core.Activate(ctx, primaryConfig, fallbackConfig, params.StrictRoute)
	switch {
	case errors.Is(err, control.ErrInvalidState):
		return protocol.Failure(request.ID, "invalid_state", err.Error(), nil)
	case errors.Is(err, control.ErrExemption):
		return protocol.Failure(request.ID, "wfp_unavailable", "could not install the dynamic WFP DNS exemption", map[string]any{"message": err.Error()})
	case err != nil:
		return protocol.Failure(request.ID, "tun_failed", "could not activate managed TUN lifecycle", map[string]any{"message": err.Error()})
	}
	return protocol.Result(request.ID, api.TunLifecycleResult{
		Accepted:              true,
		RecoveredStaleAdapter: result.RecoveredStaleAdapter,
		IPv4OnlyFallback:      result.IPv4OnlyFallback,
		Tun:                   result.Status,
	})
}

func (s *Server) authorizeTunConfig(config tun.Config) (tun.Config, error) {
	trusted := strings.TrimSpace(s.metadata.TunExecutable)
	if trusted == "" {
		return tun.Config{}, errors.New("trusted sing-box executable policy is unavailable")
	}
	trusted, err := filepath.Abs(trusted)
	if err != nil {
		return tun.Config{}, fmt.Errorf("resolve trusted sing-box executable: %w", err)
	}
	pinnedDigest := strings.TrimSpace(s.metadata.TunExecutableSHA256)
	asserted := strings.TrimSpace(config.Executable)
	if asserted != "" {
		asserted, err = filepath.Abs(asserted)
		if err != nil {
			return tun.Config{}, fmt.Errorf("resolve requested sing-box executable: %w", err)
		}
		if !strings.EqualFold(filepath.Clean(asserted), filepath.Clean(trusted)) && pinnedDigest == "" {
			return tun.Config{}, errors.New("requested sing-box executable does not match the trusted policy")
		}
	}
	// A machine service owns the pinned executable location. The desktop keeps
	// an application-local Core copy for UAC fallback, so its legacy asserted
	// path can legitimately differ after the protected ProgramData deployment.
	// Never execute that asserted path: the service policy path and digest win.
	config.Executable = filepath.Clean(trusted)
	config.ExecutableSHA256 = pinnedDigest
	config.RequireProtectedConfig = pinnedDigest != "" || s.identity.Elevated
	if config.RequireProtectedConfig {
		return tun.AuthorizeProtectedConfig(config, s.metadata.TunClientSID)
	}
	return config, nil
}

func (s *Server) deactivateTun(ctx context.Context, requestID string) protocol.Response {
	status, accepted, err := s.core.Deactivate(ctx)
	if err != nil {
		return protocol.Failure(requestID, "tun_failed", "could not deactivate managed TUN lifecycle", map[string]any{"message": err.Error()})
	}
	return protocol.Result(requestID, api.TunLifecycleResult{Accepted: accepted, Tun: status})
}

func (s *Server) handleTunLog(message string) {
	_ = s.emitEvent(api.EventLogRecord, api.LogRecordData{
		Component: "sing-box",
		Message:   message,
	})
}

func (s *Server) uptimeMilliseconds() int64 {
	return time.Since(s.started).Milliseconds()
}

func (s *Server) writeMessage(message any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.encoder.Encode(message)
}

func (s *Server) emitEvent(name string, data any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.eventSeq++
	return s.encoder.Encode(protocol.Notification(s.eventSeq, name, data))
}
