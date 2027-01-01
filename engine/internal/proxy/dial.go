package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/dns"
)

func (s *Server) dialUpstream(
	ctx context.Context,
	target string,
	channelScheduler *scheduler,
	literalIPOnly bool,
	tuneTCP bool,
) (net.Conn, Adapter, error) {
	host, port, splitErr := net.SplitHostPort(target)
	if splitErr != nil {
		return nil, Adapter{}, fmt.Errorf("target: %w", splitErr)
	}
	targetIP := net.ParseIP(host)
	if literalIPOnly && targetIP == nil {
		return nil, Adapter{}, errors.New("TUN TCP pool requires a literal IP target")
	}

	adapters := channelScheduler.adapterPool()
	excluded := make(map[string]struct{}, len(adapters))
	var recovery bindingKey
	if targetIP != nil {
		var err error
		recovery, err = channelScheduler.excludeUnavailable(adapters, excluded, networkForIP("tcp", targetIP), "")
		if err != nil {
			return nil, Adapter{}, err
		}
	}
	// Bound the entire attempt using the same live channel snapshot as
	// address-family selection. Startup links can be retired or lack a
	// newly selected IPv6-only link's NAT64 discovery requirements.
	budget := s.config.ConnectTimeout
	for _, adapter := range adapters {
		if _, skip := excluded[adapter.Name]; !skip {
			budget = max(budget, adapterConnectionBudget(s.config, adapter, targetIP))
		}
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	attempts := len(adapters) - len(excluded)
	if attempts > 2 {
		attempts = 2
	}
	var failures []error
	domain := ""
	if targetIP == nil {
		domain = normalizeDomain(host)
	}
	var comparativeFailures []string
	var timedOut []Adapter
	var evidence [2]tcpDialEvidence
	var first Adapter
	defer evidence[0].release(channelScheduler.health)
	defer evidence[1].release(channelScheduler.health)
	var miss *literalMiss
	planLiteral := channelScheduler == s.scheduler && targetIP != nil && budget == s.config.ConnectTimeout
	trackTarget := planLiteral && len(adapters) == 2
	started := channelScheduler.health.now()
	var pending *performanceLease
	defer func() {
		if pending != nil {
			pending.finish()
		}
	}()
	for attempt := range attempts {
		if err := ctx.Err(); err != nil {
			failures = append(failures, err)
			break
		}
		if pending != nil {
			pending.finish()
			pending = nil
		}
		adapter, lease, ok := channelScheduler.dialSelection(ctx, excluded, domain, host, target, recovery)
		pending = lease
		if !ok {
			if ctx.Err() != nil {
				failures = append(failures, ctx.Err())
			}
			break
		}
		excluded[adapter.Name] = struct{}{}
		if attempt == 0 {
			first = adapter
		}
		proof := &evidence[attempt]
		proof.lastAttempt = attempt+1 == attempts
		var connection net.Conn
		var err error
		plan := literalRetry{}
		if attempt == 0 && attempts == 2 && planLiteral {
			plan = channelScheduler.literalPlan(ctx, adapter, excluded, networkForIP("tcp", targetIP), target)
		}
		if plan.overlap {
			var triedBoth bool
			connection, adapter, pending, triedBoth, err = s.dialElasticPair(ctx, adapter, pending, targetIP, port, tuneTCP, plan, started, proof)
			if triedBoth && err != nil {
				if ctx.Err() == nil {
					channelScheduler.targetResult(target, Adapter{}, Adapter{}, started)
				}
				return nil, Adapter{}, err
			}
		} else if !plan.at.IsZero() {
			run, stop := context.WithDeadline(ctx, plan.at)
			connection, err = s.dialAdapterTargets(run, adapter, host, port, targetIP, channelScheduler, tuneTCP, proof)
			stop()
			if plan.other.name != "" && isConnectTimeout(err) && !time.Now().Before(plan.at) && ctx.Err() == nil {
				miss = &literalMiss{first: performanceKey(adapter), peer: plan.other, target: target}
			}
		} else {
			connection, err = s.dialAdapterTargets(ctx, adapter, host, port, targetIP, channelScheduler, tuneTCP, proof)
		}
		if err == nil {
			channelScheduler.MarkSuccess(adapter.Name, domain)
			channelScheduler.remember(domain, adapter)
			if trackTarget {
				var failed Adapter
				if len(timedOut) == 1 {
					failed = timedOut[0]
				}
				channelScheduler.targetResult(target, adapter, failed, started)
			}
			for _, failedAdapter := range comparativeFailures {
				channelScheduler.health.recordComparativeDomainFailure(failedAdapter, domain)
			}
			if attempt == 1 {
				evidence[0].compare(channelScheduler, first, proof.winner, host, targetIP)
			}
			if pending != nil {
				pending.attach()
				connection = &leasedConn{Conn: connection, lease: pending}
				pending = nil
			}
			return connection, adapter, nil
		}
		if domain != "" && !errors.Is(err, errTCPDeferred) && !errors.Is(err, context.Canceled) {
			comparativeFailures = append(comparativeFailures, adapter.Name)
		}
		// Literal-IP flows (TUN) carry no domain, so a dead-but-addressed link
		// is only detectable by comparing it with the adapter that succeeds.
		if ctx.Err() == nil && isConnectTimeout(err) {
			timedOut = append(timedOut, adapter)
		}
		failures = append(failures, fmt.Errorf("%s connect: %w", adapter.Name, err))
		if miss != nil && attempt == 1 && performanceKey(adapter) == miss.peer && !errors.Is(ctx.Err(), context.Canceled) {
			channelScheduler.rememberMiss(miss, started)
		}
	}
	if trackTarget && len(failures) >= 2 && !errors.Is(ctx.Err(), context.Canceled) {
		channelScheduler.targetResult(target, Adapter{}, Adapter{}, started)
	}
	if len(failures) == 0 {
		return nil, Adapter{}, errors.New("no adapter available")
	}
	return nil, Adapter{}, errors.Join(failures...)
}

func networkForIP(transport string, ip net.IP) string {
	if transport == "tcp" {
		if ip.To4() != nil {
			return "tcp4"
		}
		return "tcp6"
	}
	if ip.To4() != nil {
		return transport + "4"
	}
	return transport + "6"
}

func adapterSupportsNetwork(adapter Adapter, network string) bool {
	if network == "tcp6" || network == "udp6" {
		return adapter.SourceIPv6 != ""
	}
	return adapter.SourceIP != ""
}

// Check hard exclusions before family cooldowns. An exhausted link or one
// without a usable NAT64 resolver cannot serve as the alternative that
// prevents a recovery probe. Admission checks quotas again at selection.
func (s *scheduler) excludeUnavailable(adapters []Adapter, excluded map[string]struct{}, network, replacing string) (bindingKey, error) {
	now := time.Now()
	// A UDP recovery must use a verified native peer for the same family.
	allowNAT64 := replacing == "" && networkFamily(network) == "ipv4"
	missingDNS := false
	for _, a := range adapters {
		if a.Name == replacing {
			excluded[a.Name] = struct{}{}
			continue
		}
		if _, skip := excluded[a.Name]; skip {
			continue
		}
		if link := s.links[a.Name]; link != nil && (link.rule.Daily > 0 || link.rule.Monthly > 0) && !link.allowed(now) {
			excluded[a.Name] = struct{}{}
			continue
		}
		if adapterSupportsNetwork(a, network) {
			continue
		}
		if allowNAT64 {
			if adapterDNSBinding(a).CanDiscoverNAT64() {
				continue
			}
			missingDNS = true
		}
		excluded[a.Name] = struct{}{}
	}
	if missingDNS && len(excluded) == len(adapters) {
		return bindingKey{}, errors.New("NAT64 prefix discovery requires a compatible network DNS server")
	}
	return excludeCoolingFamilies(adapters, excluded, s.health, network), nil
}

// Prefer a working family on another selected NIC, but retain recovery attempts
// when every matching NIC is cooling down. IPv4 targets may use NAT64 on v6-only.
func excludeCoolingFamilies(adapters []Adapter, excluded map[string]struct{}, health *healthTable, network string) bindingKey {
	health.mu.Lock()
	defer health.mu.Unlock()
	var earliest time.Time
	var recovery bindingKey
	now := health.now()
	var cooling []string
	ready := false
	for _, a := range adapters {
		if _, skip := excluded[a.Name]; skip {
			continue
		}
		family := networkFamily(network)
		if a.SourceIP == "" && a.SourceIPv6 != "" {
			family = "ipv6" // Includes IPv4 destinations reached through NAT64.
		}
		key := familyHealthKey{performanceKey(a), family}
		p := health.families[key]
		// An offline interface cannot displace a TCP-only fallback just
		// because its per-family binding still appears healthy.
		state := health.adapters[a.Name]
		if state == nil || state.cooldownUntil.After(now) || p == nil || p.binding.CooldownUntil.After(now) {
			cooling = append(cooling, a.Name)
		} else if (network == "tcp4" || network == "tcp6") && p.until.After(now) {
			cooling = append(cooling, a.Name)
			if earliest.IsZero() || p.until.Before(earliest) {
				earliest, recovery = p.until, key.binding
			}
		} else {
			ready = true
		}
	}
	if ready {
		for _, name := range cooling {
			excluded[name] = struct{}{}
		}
		return bindingKey{}
	}
	// Preserve all fallbacks. The hint only applies within a live,
	// policy-eligible candidate tier when no family is ready.
	return recovery
}

func adapterDNSBinding(adapter Adapter) dns.Binding {
	return dns.Binding{
		Name:        adapter.Name,
		SourceIP:    adapter.SourceIP,
		IfIndex:     adapter.IfIndex,
		SourceIPv6:  adapter.SourceIPv6,
		IPv6IfIndex: adapter.IPv6IfIndex,
		DNSServers:  append([]string(nil), adapter.DNSServers...),
	}
}
