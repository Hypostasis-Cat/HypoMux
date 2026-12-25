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
	// Bound the entire attempt using the same live channel snapshot as
	// address-family selection. Startup links can be retired or lack a
	// newly selected IPv6-only link's NAT64 discovery requirements.
	budget := s.config.ConnectTimeout
	for _, adapter := range adapters {
		budget = max(budget, adapterConnectionBudget(s.config, adapter, targetIP))
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	excluded := make(map[string]struct{}, len(adapters))
	if targetIP != nil {
		network := networkForIP("tcp", targetIP)
		for _, adapter := range adapters {
			if !adapterSupportsNetwork(adapter, network) && !(targetIP.To4() != nil && adapter.SourceIPv6 != "") {
				excluded[adapter.Name] = struct{}{}
			}
		}
		excludeCoolingFamilies(adapters, excluded, channelScheduler.health, network)
	}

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
	var miss *literalMiss
	trackTarget := channelScheduler == s.scheduler && targetIP != nil && len(adapters) == 2 && budget == s.config.ConnectTimeout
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
		adapter, lease, ok := channelScheduler.dialSelection(ctx, excluded, domain, host, target)
		pending = lease
		if !ok {
			if ctx.Err() != nil {
				failures = append(failures, ctx.Err())
			}
			break
		}
		excluded[adapter.Name] = struct{}{}
		var connection net.Conn
		var err error
		plan := literalRetry{}
		if attempt == 0 && attempts == 2 && trackTarget {
			plan = channelScheduler.literalPlan(ctx, adapter, excluded, networkForIP("tcp", targetIP), target)
		}
		if plan.overlap {
			var triedBoth bool
			connection, adapter, pending, triedBoth, err = s.dialElasticPair(ctx, adapter, pending, targetIP, port, tuneTCP, plan, started)
			if triedBoth && err != nil {
				if ctx.Err() == nil {
					channelScheduler.targetResult(target, Adapter{}, Adapter{}, started)
				}
				return nil, Adapter{}, err
			}
		} else if !plan.at.IsZero() {
			run, stop := context.WithDeadline(ctx, plan.at)
			connection, err = s.dialAdapterTargets(run, adapter, host, port, targetIP, channelScheduler, tuneTCP)
			stop()
			if isConnectTimeout(err) && !time.Now().Before(plan.at) && ctx.Err() == nil {
				miss = &literalMiss{first: performanceKey(adapter), peer: plan.other, target: target}
			}
		} else {
			connection, err = s.dialAdapterTargets(ctx, adapter, host, port, targetIP, channelScheduler, tuneTCP)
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
			for _, failedAdapter := range timedOut {
				activity := channelScheduler.performance.activity(failedAdapter)
				channelScheduler.health.recordTimeoutSince(failedAdapter.Name, timeoutTargetKey(host, targetIP), started, activity)
			}
			if pending != nil {
				pending.attach()
				connection = &leasedConn{Conn: connection, lease: pending}
				pending = nil
			}
			return connection, adapter, nil
		}
		if isLocalConnectFailure(err) && (adapter.SourceIP == "" || adapter.SourceIPv6 == "") {
			channelScheduler.MarkFailure(adapter.Name)
		} else if domain != "" {
			comparativeFailures = append(comparativeFailures, adapter.Name)
		}
		// Literal-IP flows (TUN) carry no domain, so a dead-but-addressed link
		// is only detectable by comparing it with the adapter that succeeds.
		if ctx.Err() == nil && isConnectTimeout(err) {
			timedOut = append(timedOut, adapter)
		}
		failures = append(failures, fmt.Errorf("%s connect: %w", adapter.Name, err))
	}
	if miss != nil && len(failures) >= 2 && !errors.Is(ctx.Err(), context.Canceled) {
		channelScheduler.rememberMiss(miss)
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

// Prefer a working family on another selected NIC, but retain recovery attempts
// when every matching NIC is cooling down. IPv4 targets may use NAT64 on v6-only.
func excludeCoolingFamilies(adapters []Adapter, excluded map[string]struct{}, health *healthTable, network string) {
	health.mu.Lock()
	defer health.mu.Unlock()
	if len(health.families) == 0 {
		return
	}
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
		if health.families[familyHealthKey{performanceKey(a), family}].CooldownUntil.After(now) {
			cooling = append(cooling, a.Name)
		} else {
			ready = true
		}
	}
	if ready {
		for _, name := range cooling {
			excluded[name] = struct{}{}
		}
	}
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
