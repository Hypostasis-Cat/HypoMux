package config

import (
	"slices"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

const (
	AdapterWeightMin     = adapters.WeightMin
	AdapterWeightMax     = adapters.WeightMax
	AdapterWeightStep    = 1
	AdapterWeightDefault = adapters.WeightDefault
)

// Existing profiles may request approval. Each restriction removes that
// ability for one group. No setting can bypass interactive approval.
type CLIRestrictions struct {
	DisableCLINetwork   bool `json:"disable_cli_network,omitempty"`
	DisableCLIConfigure bool `json:"disable_cli_configure,omitempty"`
	DisableCLIProbe     bool `json:"disable_cli_probe,omitempty"`
	DisableCLINAT       bool `json:"disable_cli_nat,omitempty"`
	DisableCLIHotspot   bool `json:"disable_cli_hotspot,omitempty"`
}

// Settings is the desktop preference view. The routing table and subscription
// metadata travel only through their dedicated, revisioned endpoints.
type Settings struct {
	CLIRestrictions
	Local                  LocalPolicy           `json:"local_policy,omitzero"`
	DefaultOutbound        string                `json:"default_outbound"`
	SteamCDNEnabled        bool                  `json:"steam_cdn_enabled"`
	Mode                   string                `json:"mode"`
	Language               string                `json:"language"`
	ProxyRateSource        string                `json:"proxy_rate_source,omitempty"`
	TUNRateSource          string                `json:"tun_rate_source,omitempty"`
	UpdateChannel          string                `json:"update_channel,omitempty"`
	SOCKSPort              int                   `json:"socks_port"`
	HTTPPort               int                   `json:"http_port"`
	SystemProxyTakeover    bool                  `json:"system_proxy_takeover"`
	Strategy               string                `json:"strategy,omitempty"`
	Weighted               bool                  `json:"weighted"`
	StrictRoute            bool                  `json:"strict_route"`
	TUNStack               string                `json:"tun_stack"`
	WFPCompatibility       WFPCompatibilityState `json:"wfp_compatibility_state,omitempty"`
	ForceTUNBypass         bool                  `json:"force_tun_connectivity_bypass"`
	BlockedDomainBypass    bool                  `json:"blocked_domain_bypass"`
	BlockedDomainExpiry    bool                  `json:"blocked_domain_expiry"`
	DisableExternalControl bool                  `json:"disable_external_control,omitempty"`
	CloseToTray            bool                  `json:"close_to_tray"`
	HideVirtualAdapters    bool                  `json:"hide_virtual_adapters"`
	Autostart              bool                  `json:"autostart"`
	AutoStartEngine        bool                  `json:"auto_start_engine"`
	AutoConnectWiFi        bool                  `json:"auto_connect_wifi,omitempty"`
	DNSServer              string                `json:"dns_server"`
	DNSServers             []string              `json:"dns_servers,omitempty"`
	DoHServers             []string              `json:"doh_servers,omitempty"`
	DoTServers             []string              `json:"dot_servers,omitempty"`
	DNSPolicy              string                `json:"dns_policy"`
	DNSSequential          bool                  `json:"dns_sequential,omitempty"`
	DNSCustomFirst         bool                  `json:"dns_custom_first,omitempty"`
	DNSEgressMode          string                `json:"dns_egress_mode"`
	DNSAdapterID           string                `json:"dns_adapter_id,omitempty"`
	AllowedAdapterIDs      []string              `json:"allowed_adapter_ids,omitempty"`
	SelectedAdapterIDs     []string              `json:"selected_adapter_ids"`
	AdapterWeights         map[string]int        `json:"adapter_weights"`
}

// Profile is the complete persisted configuration. Embedding Settings preserves
// the flat JSON layout used by existing versions, backups and migrations.
type Profile struct {
	Settings
	ProxyServers      []routing.ProxyServer `json:"proxy_servers,omitempty"`
	RoutingMatchOrder []string              `json:"routing_match_order,omitempty"`
	RoutingRules      []routing.Rule        `json:"routing_rules"`
	RuleSets          []routing.RuleSet     `json:"rule_sets,omitempty"`
}

type WFPCompatibilityState struct {
	Status      string `json:"status,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

func Defaults() Profile {
	return Profile{
		Settings: Settings{
			DefaultOutbound:     "aggregation",
			Mode:                "tun",
			Language:            platform.DefaultLanguage(),
			UpdateChannel:       "stable",
			SOCKSPort:           10800,
			HTTPPort:            10801,
			SystemProxyTakeover: true,
			StrictRoute:         true,
			TUNStack:            "system",
			BlockedDomainExpiry: true,
			CloseToTray:         true,
			HideVirtualAdapters: true,
			DNSServer:           "223.5.5.5",
			DNSPolicy:           "auto",
			DNSEgressMode:       DNSEgressAuto,
			AdapterWeights:      map[string]int{},
		},
		RoutingRules: []routing.Rule{},
		RuleSets:     []routing.RuleSet{},
	}
}

func (value Settings) clone() Settings {
	result := value
	result.Local = value.Local.Clone()
	if value.DNSServers != nil {
		result.DNSServers = append([]string{}, value.DNSServers...)
	}
	if value.DoHServers != nil {
		result.DoHServers = append([]string{}, value.DoHServers...)
	}
	if value.DoTServers != nil {
		result.DoTServers = append([]string{}, value.DoTServers...)
	}
	result.AllowedAdapterIDs = append([]string(nil), value.AllowedAdapterIDs...)
	result.SelectedAdapterIDs = append([]string(nil), value.SelectedAdapterIDs...)
	result.AdapterWeights = cloneWeights(value.AdapterWeights)
	return result
}

func Clone(value Profile) Profile {
	value.RoutingMatchOrder = slices.Clone(value.RoutingMatchOrder)
	result := value
	result.Settings = value.Settings.clone()
	result.ProxyServers = slices.Clone(value.ProxyServers)
	result.RoutingRules = slices.Clone(value.RoutingRules)
	result.RuleSets = cloneRuleSets(value.RuleSets)
	return result
}

func cloneRuleSets(value []routing.RuleSet) []routing.RuleSet { return slices.Clone(value) }

func cloneWeights(value map[string]int) map[string]int {
	result := make(map[string]int, len(value))
	for key, weight := range value {
		result[key] = weight
	}
	return result
}

func UniqueNonEmpty(values []string) []string {
	seen := map[string]struct{}{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}
