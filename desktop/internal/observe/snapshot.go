package observe

import "time"

// Rate is measured in bytes per second. Missing readings are distinct from idle links.
type Rate struct {
	Download float64 `json:"download_bps"`
	Upload   float64 `json:"upload_bps"`
}

// NICRates is immutable after publication. Only a complete set of selected
// interfaces has a total, but an individual link can still have a valid rate.
type NICRates struct {
	Total *Rate           `json:"total,omitempty"`
	Links map[string]Rate `json:"links"`
}

type LinkScheduling struct {
	Activity        *TCPLinkActivity `json:"activity,omitempty"`
	ActiveDownloads int              `json:"active_downloads"`
	AllocationShare float64          `json:"allocation_share,omitempty"`
	SampleAgeMS     int64            `json:"sample_age_ms"`
}

type TCPLinkActivity struct {
	Downloading int    `json:"downloading"`
	Pending     int    `json:"pending"`
	Standby     string `json:"standby,omitempty"`
	NoReply     bool   `json:"no_reply,omitempty"`
}

type GameActivity struct {
	Target    int64 `json:"target"`
	Reference int64 `json:"reference"`
	Fallback  int64 `json:"fallback"`
}

type AdapterRuntime struct {
	// Agent-only metadata for the same Core sample. Never send device
	// identities or this internal representation to external tools.
	RateValid, PoolMember bool                `json:"-"`
	Kind                  string              `json:"-"`
	Weight                int                 `json:"-"`
	GameUDP               *GameActivity       `json:"game_udp,omitempty"`
	Quota                 string              `json:"quota,omitempty"`
	Scheduling            *LinkScheduling     `json:"scheduling,omitempty"`
	ID                    string              `json:"id"`
	DownloadBPS           float64             `json:"download_bps"`
	UploadBPS             float64             `json:"upload_bps"`
	Connections           int                 `json:"connections"`
	BytesDown             int64               `json:"bytes_down"`
	BytesUp               int64               `json:"bytes_up"`
	HealthState           string              `json:"health_state"`
	CooldownUntil         *time.Time          `json:"cooldown_until,omitempty"`
	IPv4Health            FamilyRuntimeHealth `json:"ipv4_health,omitempty"`
	IPv6Health            FamilyRuntimeHealth `json:"ipv6_health,omitempty"`
}

type TCPPathStatus struct {
	Phase        string     `json:"phase"`
	Reason       string     `json:"reason"`
	Rounds       int        `json:"rounds"`
	Failures     int        `json:"failures"`
	TargetGroups int        `json:"target_groups"`
	RetryAt      *time.Time `json:"retry_at,omitempty"`
}

type FamilyRuntimeHealth struct {
	TCP                 *TCPPathStatus `json:"tcp,omitempty"`
	CooldownUntil       *time.Time     `json:"cooldown_until,omitempty"`
	State               string         `json:"state"`
	Successes           uint64         `json:"successes"`
	Failures            uint64         `json:"failures"`
	ConsecutiveFailures int            `json:"consecutive_failures"`
}

// ProxySession is the configuration committed to the running proxy listeners.
// Edits made for the next launch must never update a published session.
type ProxySession struct {
	HTTPPort            int  `json:"http_port"`
	SOCKSPort           int  `json:"socks_port"`
	SystemProxyTakeover bool `json:"system_proxy_takeover"`
}

// GatewayTraffic is scoped to an exit and an immutable interface slot.
// Unlike the older NIC fields, up_bps and down_bps are bits per second.
type GatewayTraffic struct {
	ServerID string  `json:"server_id,omitempty"`
	IfIndex  int     `json:"if_index"`
	State    string  `json:"state"`
	UpBPS    uint64  `json:"up_bps"`
	DownBPS  uint64  `json:"down_bps"`
	RTTMS    float64 `json:"rtt_ms"`
	TCP      int     `json:"tcp"`
	UDP      int     `json:"udp"`
}

type GatewayPath struct {
	ExitID    string    `json:"exit_id"`
	SampledAt time.Time `json:"sampled_at"`
	GatewayTraffic
}

type LinkRecovery struct {
	Name  string `json:"name"`
	Phase string `json:"phase"`
}

type EngineSnapshot struct {
	// Local-only, independent of the Core clock and the settings revision.
	SessionID            string           `json:"-"`
	RateValid            bool             `json:"-"`
	RateSampledAt        time.Time        `json:"-"`
	TUNConnectivity      string           `json:"-"`
	GatewayPaths         []GatewayPath    `json:"gateway_paths,omitempty"`
	GameMode             bool             `json:"game_mode,omitempty"`
	SchedulingState      string           `json:"scheduling_state,omitempty"`
	EffectiveTCPStrategy string           `json:"effective_tcp_strategy,omitempty"`
	EffectiveUDPStrategy string           `json:"effective_udp_strategy,omitempty"`
	ElasticAlternatives  uint64           `json:"elastic_alternatives,omitempty"`
	BindingRefresh       string           `json:"binding_refresh,omitempty"`
	LinkRecoveries       []LinkRecovery   `json:"link_recoveries,omitempty"`
	CleanupPending       bool             `json:"cleanup_pending,omitempty"`
	ActiveProxy          *ProxySession    `json:"active_proxy,omitempty"`
	StartedAt            time.Time        `json:"started_at"`
	Stale                bool             `json:"stale,omitempty"`
	Phase                string           `json:"phase"`
	Mode                 string           `json:"mode"`
	Strategy             string           `json:"strategy,omitempty"`
	Weighted             bool             `json:"weighted"`
	Reason               string           `json:"reason,omitempty"`
	CoreConnected        bool             `json:"core_connected"`
	CoreVersion          string           `json:"core_version,omitempty"`
	CoreElevated         bool             `json:"core_elevated"`
	DownloadBPS          float64          `json:"download_bps"`
	UploadBPS            float64          `json:"upload_bps"`
	RateSource           string           `json:"rate_source,omitempty"`
	NIC                  *NICRates        `json:"nic,omitempty"`
	TUN                  *Rate            `json:"tun,omitempty"`
	Connections          int              `json:"connections"`
	SessionBytes         int64            `json:"session_bytes"`
	TCPProfile           string           `json:"tcp_profile,omitempty"`
	IPv4OnlyFallback     bool             `json:"ipv4_only_fallback,omitempty"`
	Adapters             []AdapterRuntime `json:"adapters"`
	SampledAt            time.Time        `json:"sampled_at"`
}
