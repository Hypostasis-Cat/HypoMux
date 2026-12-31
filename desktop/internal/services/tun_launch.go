package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

type tunLaunch struct {
	*startAttempt
	started  engineStartResult
	prepared preparedTUNDNS
	clash    clashAPIConfig
	params   map[string]any
	remote   map[string]engineclient.MultipathProxy
	configs  []routeConfig
}

func (a *startAttempt) startTUN(ctx context.Context, started engineStartResult) error {
	tun := tunLaunch{startAttempt: a, started: started}
	if err := tun.prepareDNS(ctx); err != nil {
		return err
	}
	if err := a.check(ctx); err != nil {
		return err
	}
	if err := tun.startSidecar(ctx); err != nil {
		return err
	}
	if err := a.check(ctx); err != nil {
		return err
	}
	tun.verify(ctx)
	return nil
}

func (tun *tunLaunch) startSidecar(ctx context.Context) (err error) {
	a := tun.startAttempt
	if len(a.network.remote) > 0 {
		path := filepath.Join(filepath.Dir(a.service.settings.ConfigPath()), "multipath", "plan.json")
		a.routes, tun.remote, err = startTUNRoutes(ctx, path, a.network, engineclient.RunMultipath)
		if err != nil {
			return err
		}
	}
	if len(tun.remote) > 0 || len(tun.settings.ProxyServers) > 0 {
		// No credentials or source files are needed for connectivity
		// verification. The running sidecar already owns its staged copy.
		defer func() {
			clear(tun.remote)
			for _, c := range tun.configs {
				if cleanupErr := c.remove(); cleanupErr != nil {
					err = errors.Join(err, fmt.Errorf("清理代理或网关运行配置失败：%w", cleanupErr))
				}
			}
		}()
	}
	if err := tun.writeConfig(ctx); err != nil {
		return err
	}
	if err := a.check(ctx); err != nil {
		return err
	}
	return tun.activate(ctx)
}

func (t *tunLaunch) prepareDNS(ctx context.Context) error {
	s, settings, selected, dnsEgress, effectiveDNSPolicy := t.service, t.settings, t.network.bindings, t.network.dns, t.policy
	s.recordStartStage("dns_preparing", nil)
	useDNSPool := effectiveDNSPolicy != "system" && (len(settings.DNSServers) > 1 || len(settings.DoHServers) > 0 || effectiveDNSPolicy == "custom" || effectiveDNSPolicy == "dot")
	var prepared preparedTUNDNS
	var dnsErr error
	if settings.ForceTUNBypass {
		prepared, dnsErr = s.prepareTUNDNSAdapter(ctx, dnsEgress.Adapter, true, useDNSPool)
	} else {
		dnsEgress, prepared, dnsErr = prepareTUNDNSEgress(ctx, dnsEgress, selected,
			func(probeCtx context.Context, adapter AdapterView) (preparedTUNDNS, error) {
				return s.prepareTUNDNSAdapter(probeCtx, adapter, false, useDNSPool)
			}, func(candidate tunDNSEgressDecision, probeErr error) {
				if s.logs != nil {
					s.logs.RecordEvent("tun_dns", "egress_probe", map[string]any{
						"adapter": candidate.Adapter.Name, "adapter_id": candidate.Adapter.ID,
						"source": candidate.Source, "verified": probeErr == nil, "error": errorText(probeErr),
					})
				}
			})
	}
	if dnsErr != nil {
		return fmt.Errorf("准备 TUN DNS 配置失败：%w", dnsErr)
	}
	dnsResult := prepared.Result
	s.recordStartStage("dns_prepared", map[string]any{
		"adapter": dnsEgress.Adapter.Name, "policy": effectiveDNSPolicy,
		"transport": dnsResult.Transport, "server": dnsResult.Server,
		"force_start": settings.ForceTUNBypass, "egress_source": dnsEgress.Source,
	})
	t.prepared = prepared
	t.network.dns = dnsEgress
	return nil
}

func (t *tunLaunch) writeConfig(ctx context.Context) error {
	return t.writeConfigWithAddresses(ctx, net.InterfaceAddrs)
}

func (t *tunLaunch) writeConfigWithAddresses(ctx context.Context, addresses func() ([]net.Addr, error)) error {
	guardIPv6, err := t.network.remoteIPv6Guard(addresses)
	if err != nil {
		return err
	}
	s, settings, selected := t.service, t.settings, t.network.bindings
	dnsEgress, systemDirectEgress := t.network.dns, t.network.bypass
	started, routingRules, compatibility := t.started, t.network.rules, t.compatibility
	effectiveDNSPolicy, effectiveStrictRoute := t.policy, t.strict
	dnsResult, dnsPool := t.prepared.Result, t.prepared.Pool
	tunAddress, addressErr := availableTunIPv4Address(settings.ForceTUNBypass)
	if addressErr != nil {
		return addressErr
	}
	if s.logs != nil {
		s.logs.RecordEvent("tun_address", "selected", map[string]any{"ipv4": tunAddress})
	}
	var hot *liveProxies
	// Never open a relay for profiles without any proxy configuration.
	// Reserve slots even if the first proxy rule is added later.
	if len(settings.ProxyServers) > 0 {
		guardIPv6 = true
		if t.routes == nil {
			t.routes = &tunRoutes{cancel: func() {}, failed: make(chan struct{})}
		}
		hot, err = startLiveProxies(t.routes, t.network, settings.ProxyServers, started.Endpoints.Channels, systemDirectEgress.Adapter)
		if err != nil {
			return err
		}
	}
	configOptions := tunConfigOptions{
		liveProxies:         hot,
		Proxies:             settings.ProxyServers,
		ProxyActive:         hot != nil,
		Remote:              t.remote,
		RemoteTargets:       t.network.remote,
		Rules:               &tunRulePlan{publisher: s.rules, digest: t.network.remoteDigest, validate: func() error { return t.check(ctx) }},
		DefaultOutbound:     settings.DefaultOutbound,
		Local:               settings.Local,
		ForceStart:          settings.ForceTUNBypass,
		IPv4Address:         tunAddress,
		Stack:               settings.TUNStack,
		DNSPolicy:           effectiveDNSPolicy,
		IPv6Available:       selectedAdaptersHaveIPv6(selected),
		GuardRemoteIPv6:     guardIPv6,
		IPv4Unavailable:     !selectedAdaptersHaveIPv4(selected),
		ConfigName:          "sing-box.json",
		RuleSets:            settings.RuleSets,
		DNSUpstreams:        dnsPool,
		SystemDirectAdapter: &systemDirectEgress.Adapter,
	}
	configDigest := ""
	configOptions.ConfigSHA256 = &configDigest
	singBox, configPath, clashAPI, configErr := writeSingBoxConfigWithOptions(
		started.Endpoints.Channels, dnsEgress.Adapter, dnsResult, routingRules, compatibility,
		effectiveStrictRoute, configOptions,
	)
	if configErr != nil {
		return configErr
	}
	if configDigest == "" {
		return errors.New("固定 TUN 配置摘要失败")
	}
	if len(t.remote) != 0 || configOptions.ProxyActive {
		t.configs = append(t.configs, routeConfig{path: configPath, digest: configDigest})
	}
	ipv4FallbackPath := ""
	ipv4FallbackDigest := ""
	dualStack := configOptions.IPv6Available && !configOptions.IPv4Unavailable
	fallbackDNS, hasIPv4DNS := t.prepared.ipv4Fallback(dnsEgress.Adapter, effectiveDNSPolicy)
	// A failed IPv6 takeover must not silently drop a remote guard.
	if dualStack && hasIPv4DNS && !guardIPv6 {
		fallbackOptions := configOptions
		fallbackOptions.IPv6Available = false
		fallbackOptions.DNSUpstreams = fallbackDNS.Pool
		fallbackOptions.ConfigName = "sing-box-ipv4.json"
		fallbackOptions.ClashAPI = &clashAPI
		fallbackOptions.ConfigSHA256 = &ipv4FallbackDigest
		_, ipv4FallbackPath, _, configErr = writeSingBoxConfigWithOptions(
			started.Endpoints.Channels, dnsEgress.Adapter, fallbackDNS.Result, routingRules, compatibility,
			effectiveStrictRoute, fallbackOptions,
		)
		if configErr != nil {
			if !errors.Is(configErr, errRuleDNSUnavailable) {
				return configErr
			}
			// The retry config is optional. Rules that require an IPv6 DNS
			// server cannot be honored after an IPv6 takeover failure, but that
			// must not block the dual-stack primary configuration.
			ipv4FallbackPath, ipv4FallbackDigest = "", ""
			if s.logs != nil {
				s.logs.RecordEvent("tun_dns", "ipv4_fallback_skipped", map[string]any{
					"adapter_id": dnsEgress.Adapter.ID,
					"reason":     "rule_dns_requires_ipv6",
					"detail":     configErr.Error(),
				})
			}
		} else {
			if ipv4FallbackDigest == "" {
				return errors.New("固定 IPv4 TUN 配置摘要失败")
			}
			if len(t.remote) != 0 || configOptions.ProxyActive {
				t.configs = append(t.configs, routeConfig{path: ipv4FallbackPath, digest: ipv4FallbackDigest})
			}
		}
	}
	if s.logs != nil {
		if dualStack && !hasIPv4DNS {
			s.logs.RecordEvent("tun_dns", "ipv4_fallback_skipped", map[string]any{
				"adapter_id": dnsEgress.Adapter.ID, "reason": "no_ipv4_dns_upstream",
			})
		}
		s.logs.RecordEvent("tun_egress", "system_direct_bound", map[string]any{
			"adapter": systemDirectEgress.Adapter.Name,
			"source":  systemDirectEgress.Source,
			"ipv4":    systemDirectEgress.Adapter.Address,
			"ipv6":    systemDirectEgress.Adapter.SourceIPv6,
		})
		s.logs.RecordEvent("tun_dns", "upstream_selected", map[string]any{
			"policy":             effectiveDNSPolicy,
			"egress_mode":        dnsEgress.Mode,
			"egress_source":      dnsEgress.Source,
			"adapter_id":         dnsEgress.Adapter.ID,
			"adapter":            dnsEgress.Adapter.Name,
			"transport":          dnsResult.Transport,
			"server":             dnsResult.Server,
			"route_exclusions":   configOptions.routeExclusions(dnsResult),
			"ipv6_available":     configOptions.IPv6Available,
			"remote_ipv6_guard":  guardIPv6,
			"tun_stack":          configOptions.Stack,
			"ipv4_fallback_file": ipv4FallbackPath,
		})
	}
	t.clash = clashAPI
	t.params = map[string]any{
		"executable":                singBox,
		"config_path":               configPath,
		"config_sha256":             configDigest,
		"ipv4_fallback_config_path": ipv4FallbackPath,
		"ipv4_fallback_sha256":      ipv4FallbackDigest,
		"startup_timeout_ms":        20000,
		"strict_route":              effectiveStrictRoute,
	}
	return nil
}

func (t *tunLaunch) activate(ctx context.Context) error {
	s := t.service
	var activated tunLifecycleResult
	s.recordStartStage("tun_activating", nil)
	if err := s.client.Request(ctx, "tun.activate", t.params, &activated); err != nil {
		if !t.hello.Elevated {
			return fmt.Errorf("TUN 需要管理员权限的独立聚合核心：%w", err)
		}
		return fmt.Errorf("启动 TUN 侧车失败：%w", err)
	}
	s.recordStartStage("tun_activated", nil)
	if activated.RecoveredStaleAdapter && s.logs != nil {
		s.logs.RecordEvent("tun_compatibility", "stale_adapter_recovered", map[string]any{
			"adapter": "HypoMux-Tun",
		})
	}
	if activated.IPv4OnlyFallback && s.logs != nil {
		s.logs.RecordEvent("tun_compatibility", "ipv4_only_fallback", map[string]any{
			"reason": "sing-box could not configure the IPv6 TUN address",
		})
	}
	if activated.Tun.State != "running" {
		return fmt.Errorf("TUN 未进入稳定运行状态：%s", activated.Tun.LastError)
	}
	// Publish these together only after the launch and its settings commit.
	t.stagedTUN = tunRuntime{
		clash: t.clash, endpoint: t.started.Endpoints.Channels["aggregation"],
		dns: t.prepared.Result, outbound: t.settings.DefaultOutbound,
		bypass: t.settings.ForceTUNBypass, ipv4OnlyFallback: activated.IPv4OnlyFallback,
	}
	return nil
}

func (t *tunLaunch) verify(ctx context.Context) {
	s, settings, started, dnsResult := t.service, t.settings, t.started, t.prepared.Result
	if !settings.ForceTUNBypass {
		s.recordStartStage("connectivity_validating", nil)
		validationReport, validationErr := probeTUNConnectivityThroughChannels(
			ctx, started.Endpoints.Channels["aggregation"], dnsResult, s.resolveConnectivityDNS,
		)
		validationReport, validationErr = discountRejectedTUNDataPath(validationReport, validationErr, settings.DefaultOutbound)
		t.stagedTUN.setConnectivityOutcome(validationErr)
		event := "startup_validated"
		if validationErr != nil {
			event = "startup_unverified"
		}
		if s.logs != nil {
			s.logs.RecordEvent("tun_connectivity", event, map[string]any{
				"checks": validationReport.Checks, "detail": validationReport.summary(),
				"error": errorText(validationErr),
			})
		}
		s.recordStartStage("connectivity_checked", map[string]any{"verified": validationErr == nil})
	} else if s.logs != nil {
		s.logs.RecordEvent("tun_connectivity", "startup_bypassed", nil)
	}
}
