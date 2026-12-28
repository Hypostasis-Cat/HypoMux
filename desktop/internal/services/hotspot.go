package services

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/hotspot"
)

type HotspotConfig = hotspot.Config
type HotspotStatus = hotspot.Status
type HotspotAdapter = hotspot.Adapter
type HotspotDevice = hotspot.Device

// This list includes disconnected physical radios, allowing a dedicated AP
// without first connecting it as an upstream. No network scan is performed.
func (s *EngineService) HotspotAdapters() ([]HotspotAdapter, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	adapters, err := listHotspotAdapters(ctx)
	if err != nil {
		return nil, err
	}
	if s.settings != nil {
		selected := s.settings.Cached().SelectedAdapterIDs
		for i := range adapters {
			for _, id := range selected {
				if adapters[i].Matches(id) {
					adapters[i].Upstream = true
					break
				}
			}
		}
	}
	return adapters, nil
}

// The worker owns a single Windows tethering session, including its original
// configuration. Closing stdin asks it to stop and restore that configuration;
// desktop crashes also close the pipe, without a persisted session lease.
type hotspotSession struct {
	id            string
	config        HotspotConfig
	onStatus      func(HotspotStatus)
	mu            sync.Mutex
	status        HotspotStatus
	input         io.WriteCloser
	done          chan struct{}
	stopOnce      sync.Once
	stopRequested bool
	// stopping is closed with the stop request so a slow broker inspection
	// never delays worker shutdown.
	stopping chan struct{}
}

func (h *hotspotSession) snapshot() HotspotStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	status := h.status
	status.SessionID = h.id
	return status
}

// Keep credentials out of telemetry and AI tools. The desktop must name the
// observed session so a delayed request cannot read a different hotspot's key.
func (s *EngineService) HotspotSessionConfig(sessionID string) (HotspotConfig, error) {
	s.mu.Lock()
	h := s.hotspot
	s.mu.Unlock()
	if h == nil || sessionID == "" || h.id != sessionID || h.snapshot().State != "running" {
		return HotspotConfig{}, errors.New("热点会话已变化，请刷新后重试")
	}
	return h.config, nil
}

func (h *hotspotSession) requestStop() {
	h.stopOnce.Do(func() {
		h.mu.Lock()
		h.stopRequested = true
		if h.status.State == "running" || h.status.State == "starting" {
			h.status.State = "stopping"
			h.status.SharingVerified = false
		}
		h.mu.Unlock()
		close(h.stopping)
		_ = h.input.Close()
	})
}

func (h *hotspotSession) stop(ctx context.Context) error {
	h.requestStop()
	select {
	case <-h.done:
		if status := h.snapshot(); !status.CleanupComplete {
			return errors.New(status.Message)
		}
		return nil
	case <-ctx.Done():
		return errors.New("热点清理尚未完成；请在 Windows 设置中检查移动热点状态")
	}
}

type hotspotSharingConnection struct {
	GUID string `json:"guid"`
	Name string `json:"name"`
	Role int    `json:"role"`
}

type hotspotSharingReply struct {
	Connections []hotspotSharingConnection `json:"connections"`
	Error       string                     `json:"error,omitempty"`
}

const hotspotSharingInspectionTimeout = 100 * time.Second

type hotspotSharingInspector func(context.Context) hotspotSharingReply

func launchHotspot(ctx context.Context, command *exec.Cmd, config HotspotConfig, inspectors ...hotspotSharingInspector) (*hotspotSession, error) {
	return launchHotspotObserved(ctx, command, config, nil, inspectors...)
}

func launchHotspotObserved(ctx context.Context, command *exec.Cmd, config HotspotConfig, onCreated func(*hotspotSession), inspectors ...hotspotSharingInspector) (*hotspotSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	input, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := command.StdoutPipe()
	if err != nil {
		_ = input.Close()
		return nil, err
	}
	// The script emits sanitized JSON failures. Discard raw PowerShell error
	// records, which may include configuration objects and passwords.
	command.Stderr = io.Discard
	configureBackgroundCommand(command)
	if err := command.Start(); err != nil {
		_ = input.Close()
		_ = output.Close()
		return nil, err
	}
	h := &hotspotSession{
		id: rand.Text(), config: config, input: input, done: make(chan struct{}), stopping: make(chan struct{}),
		status: HotspotStatus{State: "starting", SSID: config.SSID, Band: config.Band, HotspotAdapterID: config.AdapterID, CompatibilityMode: config.CompatibilityMode},
	}
	if onCreated != nil {
		onCreated(h)
	}
	ready := make(chan struct{})
	var inputMu sync.Mutex
	go func() {
		defer close(h.done)
		defer input.Close()
		signalled := false
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			var request struct {
				Kind string `json:"kind"`
			}
			if json.Unmarshal(scanner.Bytes(), &request) == nil && request.Kind == "inspect_sharing" {
				reply := hotspotSharingReply{Connections: []hotspotSharingConnection{}, Error: "管理员共享检查不可用，请更新 Core"}
				if len(inspectors) > 0 {
					inspectionCtx, inspectionCancel := context.WithCancel(context.Background())
					go func() {
						select {
						case <-h.stopping:
							inspectionCancel()
						case <-inspectionCtx.Done():
						}
					}()
					reply = inspectors[0](inspectionCtx)
					inspectionCancel()
				}
				inputMu.Lock()
				err := json.NewEncoder(input).Encode(reply)
				inputMu.Unlock()
				if err != nil {
					_ = input.Close()
				}
				continue
			}
			var status HotspotStatus
			if json.Unmarshal(scanner.Bytes(), &status) != nil {
				continue
			}
			h.mu.Lock()
			if h.stopRequested && status.CleanupComplete {
				status.State = "stopped"
				status.Message = ""
				status.SharingVerified = false
			} else if h.stopRequested && (status.State == "running" || status.State == "starting") {
				// A queued worker update must not revert the UI to running after
				// the user has requested shutdown.
				status.State = "stopping"
				status.SharingVerified = false
			}
			h.status = status
			h.mu.Unlock()
			if h.onStatus != nil {
				h.onStatus(status)
			}
			// A working AP is distinct from verified aggregation egress. Windows
			// can omit legacy ICS entries; keep that state explicitly unverified.
			if status.State == "running" && (status.SharingVerified || status.GatewayAddress != "") && !signalled {
				close(ready)
				signalled = true
			}
		}
		waitErr := command.Wait()
		h.mu.Lock()
		if h.status.State != "stopped" && h.status.State != "failed" {
			h.status.State = "failed"
			h.status.SharingVerified = false
			h.status.Message = "热点控制进程意外退出；请检查 Windows 移动热点状态"
		} else if waitErr != nil && h.status.State == "stopped" {
			h.status.State = "failed"
			h.status.Message = "热点控制进程未正常结束"
		}
		finalStatus := h.status
		h.mu.Unlock()
		if h.onStatus != nil {
			h.onStatus(finalStatus)
		}
	}()
	inputMu.Lock()
	encodeErr := json.NewEncoder(input).Encode(config)
	inputMu.Unlock()
	if err := encodeErr; err != nil {
		_ = input.Close()
		return h, fmt.Errorf("发送热点配置失败：%w", err)
	}
	select {
	case <-ready:
		return h, nil
	case <-h.done:
		message := h.snapshot().Message
		if message == "" {
			message = "热点在完成启动前停止"
		}
		return h, errors.New(message)
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.Canceled) {
			// A user stop: the worker rolls back and later statuses read stopping.
			h.requestStop()
			return h, hotspot.ErrCanceled
		}
		_ = input.Close()
		return h, errors.New("启动热点超时，正在撤销共享；请稍后检查状态")
	}
}

func (s *EngineService) HotspotStatus() HotspotStatus {
	s.mu.Lock()
	h := s.hotspot
	ready := !s.closing && s.activeTUN.endpoint != "" && s.transitionPhase == ""
	s.mu.Unlock()
	status := HotspotStatus{State: "stopped"}
	if h != nil {
		status = h.snapshot()
	}
	status.Ready = ready && hotspotSupported()
	if !hotspotSupported() {
		status.Message = "聚合热点目前仅支持 Windows 10/11"
	}
	return status
}

func (s *EngineService) StartHotspot(config HotspotConfig) (HotspotStatus, error) {
	if err := config.Validate(); err != nil {
		return s.HotspotStatus(), err
	}
	return s.startHotspot(context.Background(), config, s.hotspotLifecycle.Revision(), nil)
}

func (s *EngineService) startHotspot(parent context.Context, config HotspotConfig, revision uint64, check func(context.Context) error) (HotspotStatus, error) {
	// Allow profile discovery, configuration, startup, private-network readiness
	// and bounded broker inspection retries to finish within their deadlines.
	ctx, cancel := context.WithTimeout(parent, 150*time.Second)
	defer cancel()
	var status HotspotStatus
	err := s.hotspotLifecycle.Start(ctx, revision, func(ctx context.Context) error {
		if err := s.acquireLifecycle(ctx); err != nil {
			return err
		}
		defer s.releaseLifecycle()
		var err error
		status, err = s.launchHotspotLocked(ctx, config, check)
		return err
	})
	if err != nil {
		return s.HotspotStatus(), err
	}
	return status, nil
}

func (s *EngineService) startHotspotLocked(ctx context.Context, config HotspotConfig) (HotspotStatus, error) {
	return s.launchHotspotLocked(ctx, config, nil)
}

func (s *EngineService) launchHotspotLocked(ctx context.Context, config HotspotConfig, check func(context.Context) error) (HotspotStatus, error) {
	if err := ctx.Err(); err != nil {
		return s.HotspotStatus(), err
	}
	s.mu.Lock()
	closing, endpoint, previous := s.closing, s.activeTUN.endpoint, s.hotspot
	s.mu.Unlock()
	if closing {
		return s.HotspotStatus(), errors.New("HypoMux 正在退出")
	}
	if previous != nil {
		select {
		case <-previous.done:
			// A terminated worker cannot retry cleanup. Re-run the new worker's
			// live Off/ICS checks instead of permanently latching a stale failure.
			// Those checks still refuse to take over any active sharing session.
		default:
			return s.HotspotStatus(), errors.New("热点仍在运行或清理中，请先关闭后重试")
		}
	}
	if endpoint == "" {
		return s.HotspotStatus(), errors.New("请先在首页以 TUN 模式启动聚合，再开启热点")
	}
	var tun tunStatus
	if err := s.client.Request(ctx, "tun.status", nil, &tun); err != nil {
		return s.HotspotStatus(), err
	}
	if tun.State != "running" {
		return s.HotspotStatus(), errors.New("TUN 尚未运行，无法共享聚合出口")
	}
	if !slices.Contains(s.client.Hello().Capabilities, "hotspot.inspect") {
		return s.HotspotStatus(), errors.New("当前 Core 不支持热点共享检查，请安装新版客户端并重启 Core 服务")
	}
	command, err := hotspotCommand()
	if err != nil {
		return s.HotspotStatus(), err
	}
	if check != nil {
		// An approved CLI action reuses the existing preferences and must
		// never overwrite a change made while the prompt was open.
		if err := check(ctx); err != nil {
			return s.HotspotStatus(), err
		}
	} else if err := saveHotspotPreferences(config); err != nil {
		return s.HotspotStatus(), err
	}
	_, err = launchHotspotObserved(ctx, command, config, func(h *hotspotSession) {
		h.onStatus = newHotspotStatusLogger(s.logs)
		s.mu.Lock()
		s.hotspot = h
		s.mu.Unlock()
	}, func(ctx context.Context) hotspotSharingReply {
		// Core bounds one ICS enumeration to 45 s and may first finish one that
		// is still running; the worker script waits slightly longer than this.
		inspectionCtx, inspectionCancel := context.WithTimeout(ctx, hotspotSharingInspectionTimeout)
		defer inspectionCancel()
		reply := hotspotSharingReply{Connections: []hotspotSharingConnection{}}
		if err := s.client.Request(inspectionCtx, "hotspot.inspect", nil, &reply); err != nil {
			reply.Error = err.Error()
		}
		return reply
	})
	return s.HotspotStatus(), err
}

// Worker callbacks are serialized. Keep the log useful without recording SSIDs,
// passwords, client identities or repeatedly emitting the same polling result.
func newHotspotStatusLogger(logs *SupportLogStore) func(HotspotStatus) {
	var previous string
	return func(status HotspotStatus) {
		if logs == nil {
			return
		}
		fields := hotspotPerformanceFields(status)
		fields["cleanup_complete"] = status.CleanupComplete
		encoded, _ := json.Marshal(fields)
		if string(encoded) == previous {
			return
		}
		previous = string(encoded)
		logs.RecordEvent("hotspot", "status_changed", fields)
	}
}

func hotspotPerformanceFields(status HotspotStatus) map[string]any {
	return map[string]any{
		"state": status.State, "requested_band": status.Band,
		"configured_band": status.ConfiguredBand, "band_fallback": status.BandFallback,
		"compatibility_mode": status.CompatibilityMode, "configured_auth": status.ConfiguredAuth,
		"clients": status.Clients, "sharing_verified": status.SharingVerified,
		"transmit_link_mbps": status.TransmitLinkMbps, "receive_link_mbps": status.ReceiveLinkMbps,
		"idle_timeout": status.IdleTimeout, "stop_reason": status.StopReason,
	}
}

func (s *EngineService) stopHotspot(ctx context.Context) error {
	s.mu.Lock()
	h := s.hotspot
	s.mu.Unlock()
	if h == nil {
		return nil
	}
	return h.stop(ctx)
}

func (s *EngineService) StopHotspot() (HotspotStatus, error) {
	finish := s.hotspotLifecycle.BeginStop()
	defer finish()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := s.acquireLifecycle(ctx); err != nil {
		return s.HotspotStatus(), err
	}
	defer s.releaseLifecycle()
	return s.stopHotspotLocked(ctx)
}

func (s *EngineService) stopHotspotLocked(ctx context.Context) (HotspotStatus, error) {
	s.mu.Lock()
	if s.runtimeBindingRecovery != nil {
		s.runtimeBindingRecovery.hotspot = nil
	}
	s.mu.Unlock()
	err := s.stopHotspot(ctx)
	if err == nil {
		s.mu.Lock()
		s.hotspot = nil
		s.mu.Unlock()
	}
	return s.HotspotStatus(), err
}
