package services

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type ConnectionView struct {
	ID             uint64    `json:"id"`
	Process        string    `json:"process,omitempty"`
	Protocol       string    `json:"protocol"`
	Client         string    `json:"client,omitempty"`
	Target         string    `json:"target,omitempty"`
	Domain         string    `json:"domain,omitempty"`
	RemoteIP       string    `json:"remote_ip,omitempty"`
	RemotePort     string    `json:"remote_port,omitempty"`
	Adapter        string    `json:"adapter,omitempty"`
	Outbound       string    `json:"outbound"`
	OutboundDetail string    `json:"outbound_detail,omitempty"`
	ProxyName      string    `json:"proxy_name,omitempty"`
	StartedAt      time.Time `json:"started_at"`
	BytesUp        int64     `json:"bytes_up"`
	BytesDown      int64     `json:"bytes_down"`
}

type ConnectionListSnapshot struct {
	Phase       string           `json:"phase"`
	Mode        string           `json:"mode"`
	SampledAt   time.Time        `json:"sampled_at"`
	Connections []ConnectionView `json:"connections"`
}

func (s *EngineService) Connections() (ConnectionListSnapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Resolving processes or TUN metadata can span an automatic restart.
	// Discard the old list and allow one fresh read within the same deadline.
	for range 2 {
		s.mu.Lock()
		phase, generation := s.transitionPhase, s.runtimeGeneration
		mode, clash := s.runtimeBindingMode, s.activeTUN.clash
		var proxies *liveProxies
		if routes := s.activeTUN.routes; routes != nil {
			proxies = routes.proxies
		}
		s.mu.Unlock()
		if phase != "" {
			return ConnectionListSnapshot{
				Phase: phase, Mode: s.settings.Observation().Mode, SampledAt: time.Now(), Connections: []ConnectionView{},
			}, nil
		}
		result, err := s.readConnections(ctx, generation, mode, clash, proxies)
		if s.isCurrentGeneration(generation) {
			return result, err
		}
	}
	return ConnectionListSnapshot{}, errStaleRuntimeSample
}

func (s *EngineService) readConnections(ctx context.Context, generation uint64, mode string, clashAPI clashAPIConfig, proxies *liveProxies) (ConnectionListSnapshot, error) {
	if s.client.Hello().ProtocolVersion == 0 {
		state, err := s.readSnapshot(ctx, false)
		return ConnectionListSnapshot{Phase: state.Phase, Mode: state.Mode, SampledAt: state.SampledAt, Connections: []ConnectionView{}}, err
	}
	var status engineStatusResult
	if err := s.client.Request(ctx, "engine.status", nil, &status); err != nil {
		return ConnectionListSnapshot{}, fmt.Errorf("读取聚合核心状态失败：%w", err)
	}
	active := status.Engine.State == "running" || status.Engine.State == "degraded"
	if !active || mode == "" {
		mode = s.settings.Observation().Mode
	}
	result := ConnectionListSnapshot{
		Phase:       status.Engine.State,
		Mode:        mode,
		SampledAt:   time.Now(),
		Connections: []ConnectionView{},
	}
	if !active {
		return result, nil
	}

	var telemetry telemetryResult
	if err := s.client.Request(ctx, "engine.telemetry", map[string]any{"include_connections": true}, &telemetry); err != nil {
		return ConnectionListSnapshot{}, fmt.Errorf("读取活动连接失败：%w", err)
	}
	result.SampledAt = telemetry.SampledAt
	if len(telemetry.Connections) == 0 && proxies == nil {
		return result, nil
	}
	processes := resolveConnectionProcesses(telemetry.Connections)
	if !s.isCurrentGeneration(generation) {
		return ConnectionListSnapshot{}, errStaleRuntimeSample
	}
	flows := fetchClashConnections(ctx, clashAPI)
	var names map[string]string
	if proxies != nil && len(flows) > 0 {
		names = s.settings.ProxyNames()
	}
	result.Connections = connectionViews(telemetry.Connections, processes, flows, proxies, names)
	return result, nil
}

func connectionViews(core []connectionTelemetry, processes map[uint64]string, flows []clashConnection, proxies *liveProxies, names map[string]string) []ConnectionView {
	core, flows, views := proxies.splitConnections(core, flows, names)
	clashDetails := matchClashConnections(core, flows)
	for _, item := range core {
		// SOCKS UDP uses a long-lived TCP control association in addition to
		// one registry entry per actual UDP destination. The association has
		// no target and is transport plumbing, not a user-visible connection.
		if strings.TrimSpace(item.Target) == "" {
			continue
		}
		targetHost, targetPort := splitConnectionEndpoint(item.Target)
		remoteHost, remotePort := splitConnectionEndpoint(item.Remote)
		domain := ""
		if targetHost != "" && net.ParseIP(strings.Trim(targetHost, "[]")) == nil {
			domain = targetHost
		}
		if domain == "" {
			domain = clashDetails[item.ID].Domain
		}
		if remoteHost == "" && net.ParseIP(strings.Trim(targetHost, "[]")) != nil {
			remoteHost = targetHost
		}
		if remotePort == "" {
			remotePort = targetPort
		}
		outbound, detail := connectionOutbound(item.Channel, item.Adapter)
		process := clashDetails[item.ID].Process
		if process == "" {
			process = processes[item.ID]
		}
		process = connectionProcessLabel(process, item.Channel)
		views = append(views, ConnectionView{
			ID: item.ID, Process: process, Protocol: item.Protocol, Client: item.Client,
			Target: item.Target, Domain: domain, RemoteIP: remoteHost, RemotePort: remotePort,
			Adapter: item.Adapter, Outbound: outbound, OutboundDetail: detail,
			StartedAt: item.StartedAt, BytesUp: item.BytesUp, BytesDown: item.BytesDown,
		})
	}
	sortConnectionViews(views)
	return views
}

// TUN channels are dialed by HypoMux's own sing-box, which hides the real app,
// so that relay is not shown as the process. The ordinary SOCKS5/HTTP ports
// have no channel; a sing-box.exe there is a third-party client chained into
// HypoMux and is worth showing.
func connectionProcessLabel(process, channel string) string {
	if process == "" {
		return ""
	}
	process = filepath.Base(process)
	if channel != "" && (strings.EqualFold(process, "sing-box.exe") || strings.EqualFold(process, "hypomux-engine.exe")) {
		return ""
	}
	return process
}

func sortConnectionViews(connections []ConnectionView) {
	sort.SliceStable(connections, func(left, right int) bool {
		if connections[left].StartedAt.Equal(connections[right].StartedAt) {
			return connections[left].ID < connections[right].ID
		}
		return connections[left].StartedAt.Before(connections[right].StartedAt)
	})
}

func splitConnectionEndpoint(value string) (string, string) {
	if value == "" {
		return "", ""
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		return value, ""
	}
	return strings.Trim(host, "[]"), port
}

func connectionOutbound(channel string, adapter string) (string, string) {
	switch {
	case channel == "" || channel == "aggregation":
		return "aggregation", adapter
	case channel == "direct":
		return "direct", ""
	case strings.HasPrefix(channel, "nic_"):
		if adapter != "" {
			return "adapter", adapter
		}
		return "adapter", strings.TrimPrefix(channel, "nic_")
	default:
		return channel, adapter
	}
}
