package control

import "time"

// NetworkEdit contains only the public fields an external caller may change.
// The Agent resolves short-lived link IDs, never client-supplied bindings.
type NetworkEdit struct {
	Mode     string         `json:"mode,omitempty"`
	Strategy string         `json:"strategy,omitempty"`
	Adapters []string       `json:"adapters,omitempty"`
	Weights  map[string]int `json:"weights,omitempty"`
}

type NetworkMember struct {
	ID     string `json:"id"`
	Weight int    `json:"weight"`
}
type NetworkPlan struct {
	Mode     string          `json:"mode"`
	Strategy string          `json:"strategy"`
	Adapters []NetworkMember `json:"adapters"`
}

type NetworkSettings struct {
	Saved  NetworkPlan  `json:"saved"`
	Active *NetworkPlan `json:"active,omitempty"`
	State  string       `json:"state"`
}

type NetworkChange struct {
	Before              NetworkPlan `json:"before"`
	After               NetworkPlan `json:"after"`
	State               string      `json:"state"`
	RequiresApproval    bool        `json:"requires_approval"`
	RestartRequired     bool        `json:"restart_required"`
	ExistingConnections string      `json:"existing_connections"`
	Connections         int         `json:"connections"`
	Hint                string      `json:"hint,omitempty"`
}

type LatestOperation struct {
	ID string `json:"operation_id"`
}

type GatewayLink struct {
	ID        string    `json:"id"`
	Exit      string    `json:"exit"`
	Server    string    `json:"server"`
	Alternate bool      `json:"alternate"`
	State     string    `json:"state"`
	SampledAt time.Time `json:"sampled_at"`
	Down      uint64    `json:"down_bps"`
	Up        uint64    `json:"up_bps"`
	RTT       float64   `json:"rtt_ms,omitempty"`
	TCP       int       `json:"tcp"`
	UDP       int       `json:"udp"`
}
type GatewaySummary struct {
	State          string        `json:"state"`
	Unit           string        `json:"rate_unit"`
	AlternateInUse bool          `json:"alternate_in_use"`
	Paths          []GatewayLink `json:"paths"`
}

type SteamSummary struct {
	Configured    bool      `json:"configured"`
	Available     bool      `json:"available"`
	Enabled       bool      `json:"enabled"`
	State         string    `json:"state"`
	SampledAt     time.Time `json:"sampled_at,omitzero"`
	Recognized    uint64    `json:"recognized"`
	Replacements  uint64    `json:"effective_replacements"`
	Fallbacks     uint64    `json:"fallbacks"`
	SwitchedBytes uint64    `json:"switched_bytes,string"`
	OriginalBytes uint64    `json:"original_bytes,string"`
	Failures      uint64    `json:"transfer_failures"`
}

type RulesSummary struct {
	Total                int    `json:"total"`
	Enabled              int    `json:"enabled"`
	Process              int    `json:"process"`
	Domain               int    `json:"domain"`
	IP                   int    `json:"ip"`
	Subscriptions        int    `json:"subscriptions"`
	EnabledSubscriptions int    `json:"enabled_subscriptions"`
	PendingDownloads     int    `json:"pending_downloads"`
	State                string `json:"state"`
	RestartReason        string `json:"restart_reason,omitempty"`
}
