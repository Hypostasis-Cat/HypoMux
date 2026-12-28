package control

import "time"

// Only allowlisted observations cross the CLI pipe. Hotspot sessions,
// device identities, addresses, STUN targets and native diagnostics stay local.
type HotspotSummary struct {
	State           string `json:"state"`
	Ready           bool   `json:"ready"`
	Clients         int    `json:"clients"`
	SharingVerified bool   `json:"sharing_verified"`
	SharingCheck    string `json:"sharing_check,omitempty"`
	GatewayReady    bool   `json:"gateway_ready,omitempty"`
	CleanupComplete bool   `json:"cleanup_complete"`
	Band            string `json:"band,omitempty"`
}

type HotspotPreview struct {
	Action           string         `json:"action"`
	Current          HotspotSummary `json:"current"`
	RequiresApproval bool           `json:"requires_approval"`
}

type NATSummary struct {
	State           string    `json:"state"`
	Adapter         string    `json:"adapter,omitempty"`
	NATType         string    `json:"nat_type,omitempty"`
	Mapping         string    `json:"mapping,omitempty"`
	Filtering       string    `json:"filtering,omitempty"`
	MappingObserved *bool     `json:"mapped_endpoint_observed,omitempty"`
	FirewallLimited bool      `json:"host_firewall_limited"`
	Attempts        []string  `json:"attempts"`
	DurationMS      int64     `json:"duration_ms"`
	StartedAt       time.Time `json:"started_at,omitzero"`
	CompletedAt     time.Time `json:"completed_at,omitzero"`
}

type NATFirewallSummary struct {
	Supported bool `json:"supported"`
	Enabled   bool `json:"enabled"`
	Allowed   bool `json:"allowed"`
}

// Unknown provider values must not become a channel for native diagnostics.
func NATBehaviorCode(code string) string {
	switch code {
	case "", "direct", "endpoint_independent", "address_dependent", "address_port_dependent", "inconclusive":
		return code
	}
	return "unknown"
}

func NATAttemptCode(code string) string {
	switch code {
	case "success", "host_firewall", "timeout", "unsupported", "fake_ip", "resolve_failed", "invalid_response", "network_error":
		return code
	}
	return "unknown"
}

type WFPSummary struct {
	Supported         bool      `json:"supported"`
	EngineAvailable   bool      `json:"engine_available"`
	StrictRoute       bool      `json:"strict_route"`
	RememberedFailure bool      `json:"remembered_failure"`
	CheckedAt         time.Time `json:"checked_at"`
}
