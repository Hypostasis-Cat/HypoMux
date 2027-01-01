package config

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// UpdateFields merges only Settings-page preferences under the persistence
// lock. Routing, scheduling and startup registration have dedicated services.
func (s *Store) UpdateFields(values Settings, fields []string) (Settings, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	if len(fields) == 0 {
		return Settings{}, errors.New("请选择要修改的设置")
	}
	// Some clients still include the legacy primary DNS field alongside
	// the ordered list. Field order must not change the chosen resolver.
	if slices.Contains(fields, "dns_server") && slices.Contains(fields, "dns_servers") {
		primary := net.ParseIP(strings.TrimSpace(values.DNSServer))
		if len(values.DNSServers) == 0 || primary == nil || !primary.Equal(net.ParseIP(strings.TrimSpace(values.DNSServers[0]))) {
			return Settings{}, errors.New("首选 DNS 与地址列表第一项不一致")
		}
	}
	next := s.settings
	next.Settings = next.Settings.clone()
	for _, field := range fields {
		switch field {
		case "local_policy":
			next.Local = values.Local.Clone()
		case "default_outbound":
			next.DefaultOutbound = values.DefaultOutbound
		case "language":
			next.Language = values.Language
		case "proxy_rate_source":
			if !validRateSource(values.ProxyRateSource, false) {
				return Settings{}, errors.New("代理模式下的速率来源无效")
			}
			next.ProxyRateSource = values.ProxyRateSource
		case "tun_rate_source":
			if !validRateSource(values.TUNRateSource, true) {
				return Settings{}, errors.New("TUN 模式下的速率来源无效")
			}
			next.TUNRateSource = values.TUNRateSource
		case "update_channel":
			next.UpdateChannel = values.UpdateChannel
		case "socks_port":
			next.SOCKSPort = values.SOCKSPort
		case "http_port":
			next.HTTPPort = values.HTTPPort
		case "system_proxy_takeover":
			next.SystemProxyTakeover = values.SystemProxyTakeover
		case "strict_route":
			next.StrictRoute = values.StrictRoute
		case "tun_stack":
			next.TUNStack = values.TUNStack
		case "force_tun_connectivity_bypass":
			next.ForceTUNBypass = values.ForceTUNBypass
		case "blocked_domain_bypass":
			next.BlockedDomainBypass = values.BlockedDomainBypass
		case "blocked_domain_expiry":
			next.BlockedDomainExpiry = values.BlockedDomainExpiry
		case "disable_external_control":
			next.DisableExternalControl = values.DisableExternalControl
		case "disable_cli_network":
			next.DisableCLINetwork = values.DisableCLINetwork
		case "disable_cli_configure":
			next.DisableCLIConfigure = values.DisableCLIConfigure
		case "disable_cli_probe":
			next.DisableCLIProbe = values.DisableCLIProbe
		case "disable_cli_nat":
			next.DisableCLINAT = values.DisableCLINAT
		case "disable_cli_hotspot":
			next.DisableCLIHotspot = values.DisableCLIHotspot
		case "close_to_tray":
			next.CloseToTray = values.CloseToTray
		case "hide_virtual_adapters":
			next.HideVirtualAdapters = values.HideVirtualAdapters
		case "auto_connect_wifi":
			next.AutoConnectWiFi = values.AutoConnectWiFi
		case "dns_server":
			next.DNSServer = values.DNSServer
			if len(next.DNSServers) > 0 {
				next.DNSServers[0] = values.DNSServer
			}
		case "dns_servers":
			next.DNSServers = append([]string{}, values.DNSServers...)
		case "doh_servers":
			next.DoHServers = append([]string{}, values.DoHServers...)
		case "dot_servers":
			next.DoTServers = append([]string{}, values.DoTServers...)
		case "dns_policy":
			next.DNSPolicy = values.DNSPolicy
		case "dns_sequential":
			next.DNSSequential = values.DNSSequential
		case "dns_custom_first":
			next.DNSCustomFirst = values.DNSCustomFirst
		case "dns_egress_mode":
			next.DNSEgressMode = values.DNSEgressMode
		case "dns_adapter_id":
			next.DNSAdapterID = values.DNSAdapterID
		default:
			return Settings{}, fmt.Errorf("不支持通过设置页修改字段：%s", field)
		}
	}
	if err := s.updateLocked(next); err != nil {
		return Settings{}, err
	}
	return s.settings.Settings.clone(), nil
}

func (s *Store) updateLocked(next Profile) error {
	var err error
	next, err = normalizeDNSSettings(next)
	if err != nil {
		return err
	}
	if next.UpdateChannel == "" {
		next.UpdateChannel = s.settings.UpdateChannel
		if next.UpdateChannel == "" {
			next.UpdateChannel = "stable"
		}
	}

	// A legacy request may have no explicit default outbound.
	if next.DefaultOutbound == "" {
		next.DefaultOutbound = s.settings.DefaultOutbound
	}
	if err := next.Local.Validate(next.DefaultOutbound); err != nil {
		return err
	}
	if next.DNSEgressMode == "" {
		next.DNSEgressMode = DNSEgressAuto
	}
	if err := Validate(next); err != nil {
		return err
	}
	// The compatibility result is device-owned state, not a user-editable
	// preference. Ordinary settings writes must not erase or forge it.
	next.WFPCompatibility = s.settings.WFPCompatibility
	if !s.settings.StrictRoute && next.StrictRoute {
		next.WFPCompatibility = WFPCompatibilityState{}
	}
	next.SelectedAdapterIDs = UniqueNonEmpty(next.SelectedAdapterIDs)
	next.DNSAdapterID = strings.TrimSpace(next.DNSAdapterID)
	if next.AdapterWeights == nil {
		next.AdapterWeights = map[string]int{}
	}
	if next.RoutingRules == nil {
		next.RoutingRules = []routing.Rule{}
	}
	if next.RuleSets == nil {
		next.RuleSets = []routing.RuleSet{}
	}
	return s.commitLocked(next)
}

func (s *Store) SetAutostart(enabled bool) (Settings, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	if err := s.checkDiskProfile(); err != nil {
		return Settings{}, err
	}
	previousEnabled, err := s.autostartEnabled()
	if err != nil {
		return Settings{}, err
	}
	s.markAutostartTransition()
	defer s.markAutostartTransition()
	if err := s.setAutostart(enabled); err != nil {
		return Settings{}, err
	}
	next := Clone(s.settings)
	next.Autostart = enabled
	if !enabled {
		next.AutoStartEngine = false
	}
	if err := s.commitLocked(next); err != nil {
		if rollbackErr := s.setAutostart(previousEnabled); rollbackErr != nil {
			return Settings{}, fmt.Errorf("%w；恢复开机自启状态失败：%v", err, rollbackErr)
		}
		return Settings{}, err
	}
	return s.settings.Settings.clone(), nil
}

func (s *Store) SetAutoStartEngine(enabled bool) (Settings, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	if enabled {
		autostartEnabled, err := s.autostartEnabled()
		if err != nil {
			return Settings{}, err
		}
		if !autostartEnabled {
			return Settings{}, errors.New("请先开启开机自动启动")
		}
	}
	next := Clone(s.settings)
	if enabled {
		next.Autostart = true
	}
	next.AutoStartEngine = enabled
	if err := s.commitLocked(next); err != nil {
		return Settings{}, err
	}
	return s.settings.Settings.clone(), nil
}
