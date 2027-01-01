// Package v1 defines the transport DTOs exposed by protocol version 1.
//
// These types are deliberately independent of any UI toolkit. Their JSON
// representation is the public boundary consumed by desktop clients.
package v1

import (
	"runtime"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/diagnostic"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/dns"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/protocol"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/proxy"
	engineRuntime "github.com/Hypostasis-Cat/HypoMux/engine/internal/runtime"
	"github.com/Hypostasis-Cat/HypoMux/engine/internal/tun"
)

const (
	MethodEngineHello            = "engine.hello"
	MethodEngineStatus           = "engine.status"
	MethodEngineScheduling       = "engine.scheduling"
	MethodEngineStart            = "engine.start"
	MethodEngineStop             = "engine.stop"
	MethodEngineTelemetry        = "engine.telemetry"
	MethodSteamCDNConfigure      = "steam_cdn.configure"
	MethodDomainQuarantineUpdate = "domain_quarantine.update"
	MethodTunActivate            = "tun.activate"
	MethodTunStatus              = "tun.status"
	MethodTunDeactivate          = "tun.deactivate"
	MethodDNSResolve             = "dns.resolve"
	MethodDNSStatus              = "dns.status"
	MethodDNSDoHRelay            = "dns.dohRelay"
	MethodHealthCheck            = "health.check"
	MethodDiagnosticRun          = "diagnostic.run"
	MethodMTUSet                 = "mtu.set"
	MethodWFPInspect             = "wfp.inspect"
	MethodHotspotInspect         = "hotspot.inspect"
	MethodHostShutdown           = "host.shutdown"

	EventEngineStateChanged  = "engine.state_changed"
	EventDNSFallbackRequired = "dns.fallback_required"
	EventTunStateChanged     = "tun.state_changed"
	EventLogRecord           = "log.record"
	EventHostExiting         = "host.exiting"
)

var capabilities = []string{
	MethodEngineHello,
	MethodEngineStatus,
	MethodEngineStart,
	MethodEngineScheduling,
	MethodEngineStop,
	MethodEngineTelemetry,
	MethodSteamCDNConfigure,
	MethodDomainQuarantineUpdate,
	MethodTunActivate,
	MethodTunStatus,
	MethodTunDeactivate,
	MethodDNSResolve,
	MethodDNSStatus,
	MethodDNSDoHRelay,
	MethodHealthCheck,
	MethodDiagnosticRun,
	MethodMTUSet,
	MethodWFPInspect,
	MethodHotspotInspect,
	MethodHostShutdown,
}

// Capabilities returns a copy so callers cannot mutate the advertised
// protocol surface.
func Capabilities() []string {
	return append([]string(nil), capabilities...)
}

type HelloResult struct {
	GameMode             bool                `json:"game_mode,omitempty"`
	LocalPolicy          bool                `json:"local_policy,omitempty"`
	Engine               string              `json:"engine"`
	EngineVersion        string              `json:"engine_version"`
	Commit               string              `json:"commit"`
	ProtocolVersion      int                 `json:"protocol_version"`
	Transport            string              `json:"transport"`
	SchedulingStrategies []string            `json:"scheduling_strategies"`
	Capabilities         []string            `json:"capabilities"`
	Modes                []string            `json:"modes"`
	ModeFeatures         map[string][]string `json:"mode_features"`
	OS                   string              `json:"os"`
	Arch                 string              `json:"arch"`
	PID                  int                 `json:"pid"`
	Elevated             bool                `json:"elevated"`
	StartedAt            time.Time           `json:"started_at"`
}

func NewHelloResult(
	engine string,
	engineVersion string,
	commit string,
	pid int,
	elevated bool,
	startedAt time.Time,
) HelloResult {
	return HelloResult{
		Engine:               engine,
		EngineVersion:        engineVersion,
		Commit:               commit,
		ProtocolVersion:      protocol.Version,
		Transport:            protocol.Transport,
		Capabilities:         Capabilities(),
		SchedulingStrategies: []string{proxy.StrategyRoundRobin, proxy.StrategyWeighted, proxy.StrategyAdaptive, proxy.StrategyLatency, proxy.StrategyElastic},
		LocalPolicy:          true,
		GameMode:             true,
		Modes:                []string{"proxy", "tun_tcp_pool"},
		ModeFeatures: map[string][]string{
			"proxy": {
				"socks5_connect",
				"http_connect",
				"source_bound_dns",
				"ipv6_egress",
				"adaptive_health",
				"domain_quarantine",
				"pool_suspend",
				"dns_priority",
			},
			"tun_tcp_pool": {
				"tcp_connect",
				"udp_associate",
				"ipv6_egress",
				"adaptive_health",
				"managed_tun_lifecycle",
				"dynamic_nic_channels",
				"sparse_nic_channels",
				"pool_suspend",
				"dns_priority",
			},
		},
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		PID:       pid,
		Elevated:  elevated,
		StartedAt: startedAt,
	}
}

type HealthResult struct {
	OK           bool                `json:"ok"`
	State        engineRuntime.State `json:"state"`
	HostUptimeMS int64               `json:"host_uptime_ms"`
}

type StatusResult struct {
	CleanupPending bool                   `json:"cleanup_pending,omitempty"`
	Engine         engineRuntime.Snapshot `json:"engine"`
	HostUptimeMS   int64                  `json:"host_uptime_ms"`
	Proxy          *ProxyStatus           `json:"proxy,omitempty"`
	Tun            *tun.Status            `json:"tun,omitempty"`
}

type ProxyStatus struct {
	Mode      string                  `json:"mode"`
	Running   bool                    `json:"running"`
	Endpoints proxy.Endpoints         `json:"endpoints"`
	Telemetry proxy.TelemetrySnapshot `json:"telemetry"`
}

type DiagnosticRunParams struct {
	SourceIP string `json:"src_ip"`
	TargetIP string `json:"target_ip"`
	Count    int    `json:"count"`
	Timeout  int    `json:"timeout_ms"`
}

type WFPInspectParams struct {
	Repair bool `json:"repair"`
}

type WFPInspectResult = platform.WFPStatus

func (p DiagnosticRunParams) Config() diagnostic.Config {
	return diagnostic.Config{
		SourceIP: p.SourceIP,
		TargetIP: p.TargetIP,
		Count:    p.Count,
		Timeout:  time.Duration(p.Timeout) * time.Millisecond,
	}
}

type EngineStartParams struct {
	Local                 proxy.LocalPolicy            `json:"local_policy,omitzero"`
	SparseNICChannels     bool                         `json:"sparse_nic_channels,omitempty"`
	SteamCDNEnabled       bool                         `json:"steam_cdn_enabled,omitempty"`
	Mode                  string                       `json:"mode"`
	ListenHost            string                       `json:"listen_host"`
	SOCKSPort             int                          `json:"socks_port"`
	HTTPPort              int                          `json:"http_port"`
	Strategy              string                       `json:"strategy,omitempty"`
	Weighted              bool                         `json:"weighted"`
	Adapters              []proxy.Adapter              `json:"adapters"`
	Channels              []proxy.Channel              `json:"channels,omitempty"`
	ConnectTimeoutMS      int                          `json:"connect_timeout_ms"`
	DNS                   DNSStartConfig               `json:"dns"`
	DomainIsolation       *bool                        `json:"domain_isolation,omitempty"`
	DomainIsolationExpiry *bool                        `json:"domain_isolation_expiry,omitempty"`
	DomainQuarantines     []proxy.DomainQuarantineSeed `json:"domain_quarantines,omitempty"`
}

type DNSStartConfig struct {
	Sequential     bool     `json:"sequential,omitempty"`
	CustomFirst    bool     `json:"custom_first,omitempty"`
	Policy         string   `json:"policy"`
	LegacyServers  []string `json:"legacy_servers"`
	DoHServers     []string `json:"doh_servers,omitempty"`
	DoTServers     []string `json:"dot_servers,omitempty"`
	CacheTTLMS     int      `json:"cache_ttl_ms"`
	QueryTimeoutMS int      `json:"query_timeout_ms"`
}

func (c DNSStartConfig) ResolverConfig() dns.Config {
	return dns.Config{
		Sequential:    c.Sequential,
		CustomFirst:   c.CustomFirst,
		Policy:        c.Policy,
		LegacyServers: append([]string(nil), c.LegacyServers...),
		DoHServers:    append([]string(nil), c.DoHServers...),
		DoTServers:    append([]string(nil), c.DoTServers...),
		CacheTTL:      time.Duration(c.CacheTTLMS) * time.Millisecond,
		QueryTimeout:  time.Duration(c.QueryTimeoutMS) * time.Millisecond,
	}
}

func (p EngineStartParams) ProxyConfig() proxy.Config {
	// DomainIsolation and DomainIsolationExpiry stay nil when the client omits
	// them: proxy.normalizeConfig owns the nil -> true default, and duplicating
	// it here is how the two would drift apart.
	return proxy.Config{
		Local:                 p.Local,
		SparseNICChannels:     p.SparseNICChannels,
		SteamCDNEnabled:       p.SteamCDNEnabled,
		ListenHost:            p.ListenHost,
		SOCKSPort:             p.SOCKSPort,
		HTTPPort:              p.HTTPPort,
		Strategy:              p.Strategy,
		Weighted:              p.Weighted,
		Adapters:              p.Adapters,
		Channels:              p.Channels,
		ConnectTimeout:        time.Duration(p.ConnectTimeoutMS) * time.Millisecond,
		DNS:                   p.DNS.ResolverConfig(),
		DomainIsolation:       p.DomainIsolation,
		DomainIsolationExpiry: p.DomainIsolationExpiry,
		DomainQuarantines:     append([]proxy.DomainQuarantineSeed(nil), p.DomainQuarantines...),
	}
}

type EngineStartResult struct {
	State     engineRuntime.Snapshot `json:"state"`
	StartedAt time.Time              `json:"started_at"`
	Mode      string                 `json:"mode"`
	Endpoints proxy.Endpoints        `json:"endpoints"`
}

type EngineStopResult struct {
	Accepted bool                   `json:"accepted"`
	State    engineRuntime.Snapshot `json:"state"`
}

type EngineTelemetryParams struct {
	IncludeConnections bool `json:"include_connections"`
}

type TunActivateParams struct {
	Executable             string `json:"executable"`
	ConfigPath             string `json:"config_path"`
	ConfigSHA256           string `json:"config_sha256,omitempty"`
	IPv4FallbackConfigPath string `json:"ipv4_fallback_config_path,omitempty"`
	IPv4FallbackSHA256     string `json:"ipv4_fallback_sha256,omitempty"`
	StartupTimeoutMS       int    `json:"startup_timeout_ms"`
	StrictRoute            bool   `json:"strict_route"`
}

func (p TunActivateParams) Config() tun.Config {
	return tun.Config{
		Executable:     p.Executable,
		ConfigPath:     p.ConfigPath,
		ConfigSHA256:   p.ConfigSHA256,
		StartupTimeout: time.Duration(p.StartupTimeoutMS) * time.Millisecond,
	}
}

func (p TunActivateParams) IPv4FallbackConfig() tun.Config {
	return tun.Config{
		Executable:     p.Executable,
		ConfigPath:     p.IPv4FallbackConfigPath,
		ConfigSHA256:   p.IPv4FallbackSHA256,
		StartupTimeout: time.Duration(p.StartupTimeoutMS) * time.Millisecond,
	}
}

type TunLifecycleResult struct {
	Accepted              bool       `json:"accepted"`
	RecoveredStaleAdapter bool       `json:"recovered_stale_adapter,omitempty"`
	IPv4OnlyFallback      bool       `json:"ipv4_only_fallback,omitempty"`
	Tun                   tun.Status `json:"tun"`
}

type LogRecordData struct {
	Component string `json:"component"`
	Message   string `json:"message"`
}

type DNSResolveParams struct {
	Bootstrap  bool           `json:"bootstrap,omitempty"`
	TimeoutMS  int            `json:"timeout_ms,omitempty"`
	Domain     string         `json:"domain"`
	Adapter    string         `json:"adapter"`
	RecordType dns.RecordType `json:"record_type"`
}

type DNSFallbackRequiredData struct {
	Adapter string `json:"adapter"`
	Policy  string `json:"policy"`
	Reason  string `json:"reason"`
}

type DNSDoHRelayParams struct {
	Adapter  string       `json:"adapter"`
	Endpoint dns.Endpoint `json:"endpoint"`
}

type DNSDoHRelayResult struct {
	Address string `json:"address"`
}

type ShutdownResult struct {
	Accepted bool `json:"accepted"`
}

type HostExitingData struct {
	Reason string `json:"reason"`
}
