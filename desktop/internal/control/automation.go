package control

import "time"

// Only these projections cross the automation boundary. Never embed a
// desktop snapshot, raw error, adapter name or diagnostic detail here.
type AutomationStatus struct {
	CleanupPending bool      `json:"cleanup_pending,omitempty"`
	Sequence       uint64    `json:"sequence,omitempty,string"`
	Phase          string    `json:"phase"`
	Mode           string    `json:"mode"`
	Strategy       string    `json:"strategy"`
	Connected      bool      `json:"core_connected"`
	Stale          bool      `json:"stale"`
	Download       float64   `json:"download_bps"`
	Upload         float64   `json:"upload_bps"`
	Connections    int       `json:"connections"`
	SessionBytes   int64     `json:"session_bytes,string"`
	SampledAt      time.Time `json:"sampled_at"`
	// Legacy Agents can omit validity. Only CLI responses may include session IDs.
	SampleValid         *bool  `json:"sample_valid,omitempty"`
	SessionID           string `json:"session_id,omitempty"`
	StartedNewSession   *bool  `json:"started_new_session,omitempty"`
	Connectivity        string `json:"connectivity,omitempty"`
	IPv4OnlyFallback    bool   `json:"ipv4_only_fallback,omitempty"`
	SystemProxyTakeover *bool  `json:"system_proxy_takeover,omitempty"`
}

type AutomationLink struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"`
	Allowed       bool      `json:"allowed"`
	Selected      bool      `json:"selected"`
	Weight        int       `json:"weight"`
	Download      float64   `json:"download_bps"`
	Upload        float64   `json:"upload_bps"`
	Connections   int       `json:"connections"`
	SampledAt     time.Time `json:"sampled_at,omitzero"`
	SampleValid   *bool     `json:"sample_valid,omitempty"`
	Online        *bool     `json:"online,omitempty"`
	IPv4Available *bool     `json:"ipv4_available,omitempty"`
	Participating *bool     `json:"participating,omitempty"`
	Health        string    `json:"health_state,omitempty"`
}

type TrafficSnapshot struct {
	AutomationStatus
	RateSampledAt time.Time        `json:"rate_sampled_at,omitzero"`
	Adapters      []AutomationLink `json:"adapters"`
}

type AgentVersion struct {
	Agent         string `json:"agent_version"`
	Core          string `json:"core_version,omitempty"`
	CoreConnected bool   `json:"core_connected"`
}

// Only proxy.show may return local listener ports.
type ProxyStatus struct {
	Active              bool   `json:"active"`
	Phase               string `json:"phase"`
	Mode                string `json:"mode"`
	Stale               bool   `json:"stale"`
	HTTPPort            int    `json:"http_port,omitempty"`
	SOCKSPort           int    `json:"socks_port,omitempty"`
	SystemProxyTakeover bool   `json:"system_proxy_takeover"`
}

type Finding struct {
	Code   string `json:"code"`
	Level  string `json:"level"`
	Hint   string `json:"hint"`
	LinkID string `json:"link_id,omitempty"`
}

type DiagnosticLink struct {
	ID           string    `json:"id"`
	Status       string    `json:"status"`
	BoundTCPOK   bool      `json:"bound_tcp_ok"`
	LossRate     *int      `json:"loss_rate,omitempty"`
	AvgLatencyMS *int      `json:"avg_latency_ms,omitempty"`
	JitterMS     *int      `json:"jitter_ms,omitempty"`
	Issues       []Finding `json:"issues"`
}

type DiagnosticSummary struct {
	State       string           `json:"state"`
	StartedAt   time.Time        `json:"started_at,omitzero"`
	CompletedAt time.Time        `json:"completed_at,omitzero"`
	Total       int              `json:"total"`
	Completed   int              `json:"completed"`
	Results     []DiagnosticLink `json:"results"`
	Hint        string           `json:"hint,omitempty"`
}

type PreflightSummary struct {
	Available            bool      `json:"available"`
	Ready                bool      `json:"ready"`
	CheckedAt            time.Time `json:"checked_at,omitzero"`
	Selected             []string  `json:"selected"`
	EngineAvailable      bool      `json:"engine_available"`
	SingBoxAvailable     bool      `json:"sing_box_available"`
	StrictRouteRequested bool      `json:"strict_route_requested"`
	EffectiveStrictRoute bool      `json:"effective_strict_route"`
	Issues               []Finding `json:"issues"`
}

type SupportReport struct {
	Version     AgentVersion      `json:"version"`
	Status      AutomationStatus  `json:"status"`
	Adapters    []AutomationLink  `json:"adapters"`
	Diagnostics DiagnosticSummary `json:"diagnostics"`
	Preflight   PreflightSummary  `json:"preflight"`
	Issues      []Finding         `json:"issues"`
}
