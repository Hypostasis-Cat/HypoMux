package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/dns"
)

const connectionAttemptDelay = 250 * time.Millisecond
const nat64AttemptDelay = 2 * time.Second
const maxTargetAddressesPerFamily = 8

func adapterConnectionBudget(config Config, adapter Adapter, literal net.IP) time.Duration {
	budget := config.ConnectTimeout
	if literal == nil || (literal.To4() != nil && adapter.SourceIP == "") {
		budget += config.DNS.QueryTimeout
	}
	if literal == nil && adapter.SourceIP == "" && len(adapter.DNSServers) > 0 {
		budget += config.DNS.QueryTimeout + nat64AttemptDelay
	}
	return budget
}

type targetBatch struct {
	addresses []net.IP
	err       error
}
type targetDialResult struct {
	connection net.Conn
	ip         net.IP
	err        error
}

func (s *Server) dialTarget(ctx context.Context, adapter Adapter, ip net.IP, port string, tune bool) targetDialResult {
	if err := ctx.Err(); err != nil {
		return targetDialResult{ip: ip, err: err}
	}
	dialer, err := boundNetworkDialer(adapter, s.config.ConnectTimeout, networkForIP("tcp", ip))
	if err != nil {
		return targetDialResult{ip: ip, err: err}
	}
	if tune {
		enableTCPDialerTuning(dialer)
	}
	dialCtx, stop := context.WithTimeout(ctx, s.config.ConnectTimeout)
	defer stop()
	conn, err := s.dialTCP(dialCtx, dialer, net.JoinHostPort(ip.String(), port))
	return targetDialResult{conn, ip, err}
}

func (r targetDialResult) finish(ctx context.Context, adapter Adapter, scheduler *scheduler, tune bool, evidence *tcpDialEvidence) (net.Conn, error) {
	network := networkForIP("tcp", r.ip)
	if err := ctx.Err(); err != nil {
		r.err = err
	}
	if r.err == nil && r.connection != nil {
		evidence.winner = network
		scheduler.health.recordFamily(adapter, network, true)
		if tune {
			tuneTCPConnection(r.connection)
		}
		if addr, ok := netip.AddrFromSlice(r.ip); ok {
			scheduler.watchLatencyAddr(addr)
		}
		return r.connection, nil
	}
	if r.connection != nil {
		r.connection.Close()
	}
	if r.err == nil {
		r.err = errors.New("dial returned no connection")
	}
	if !errors.Is(r.err, context.Canceled) {
		evidence.failure(scheduler, adapter, network, r.err)
	}
	return nil, fmt.Errorf("%s: %w", r.ip, r.err)
}

// DNS and dials overlap: a slow A/AAAA lookup cannot hold up the other family.
// Two in-flight sockets and eight addresses per family bound each attempt.
func (s *Server) dialAdapterTargets(ctx context.Context, adapter Adapter, host, port string, literal net.IP, scheduler *scheduler, tune bool, evidence *tcpDialEvidence) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, adapterConnectionBudget(s.config, adapter, literal))
	defer cancel()
	if literal != nil {
		if literal.To4() != nil && adapter.SourceIP == "" {
			translated, err := s.resolver.TranslateIPv4(ctx, adapterDNSBinding(adapter), literal)
			if err != nil {
				return nil, err
			}
			literal = translated
		}
		// A literal has no competing DNS families or fallback addresses. Dial
		// it directly under the same timeout and cancellation as a race.
		if !evidence.begin(scheduler, adapter, networkForIP("tcp", literal)) {
			return nil, errTCPDeferred
		}
		return s.dialTarget(ctx, adapter, literal, port, tune).finish(ctx, adapter, scheduler, tune, evidence)
	}
	batches := make(chan targetBatch, 2)
	resolving := 0
	var queue []net.IP
	var requestNAT64 chan struct{}
	if s.resolver == nil {
		return nil, errors.New("DNS resolver is unavailable")
	}
	// Resolve both bound families even when only TCP admission is paused.
	// A domain may have records for just the paused family. Keep it as
	// the last resort if the other family yields no working destination.
	ready4 := adapter.SourceIP != "" && scheduler.health.bindingAvailable(adapter, "tcp4")
	ready6 := adapter.SourceIPv6 != "" && scheduler.health.bindingAvailable(adapter, "tcp6")
	var deferred []net.IP
	if adapter.SourceIP == "" && adapter.SourceIPv6 != "" && len(adapter.DNSServers) > 0 {
		// RFC 8305: let native IPv6 win, then synthesize A records using
		// this network's prefix when a public resolver does not do DNS64.
		requestNAT64 = make(chan struct{}, 1)
		resolving++
		go func() {
			timer := time.NewTimer(nat64AttemptDelay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-requestNAT64:
			case <-ctx.Done():
				return
			}
			answer, err := s.resolver.Resolve(ctx, dns.Query{Domain: host, RecordType: dns.RecordA, Binding: adapterDNSBinding(adapter)})
			batch := targetBatch{err: err}
			if err == nil {
				addresses := answer.Addresses
				if len(addresses) == 0 {
					addresses = []string{answer.Address}
				}
				for _, address := range addresses {
					ip := net.ParseIP(address)
					if ip == nil || ip.To4() == nil || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
						continue
					}
					translated, err := s.resolver.TranslateIPv4(ctx, adapterDNSBinding(adapter), ip)
					if err != nil {
						batch.err = err
						break
					}
					batch.addresses = append(batch.addresses, translated)
					if len(batch.addresses) == maxTargetAddressesPerFamily {
						break
					}
				}
				if len(batch.addresses) == 0 && batch.err == nil {
					batch.err = errors.New("no IPv4 target available for NAT64")
				}
			}
			select {
			case batches <- batch:
			case <-ctx.Done():
			}
		}()
	}
	for _, record := range []dns.RecordType{dns.RecordA, dns.RecordAAAA} {
		if (record == dns.RecordA && adapter.SourceIP == "") || (record == dns.RecordAAAA && adapter.SourceIPv6 == "") {
			continue
		}
		if (ready4 || ready6) && ((record == dns.RecordA && !ready4) || (record == dns.RecordAAAA && !ready6)) {
			continue
		}
		resolving++
		go func(record dns.RecordType) {
			answer, err := s.resolver.Resolve(ctx, dns.Query{Domain: host, RecordType: record, Binding: adapterDNSBinding(adapter)})
			batch := targetBatch{err: err}
			if err == nil {
				addresses := answer.Addresses
				if len(addresses) == 0 {
					addresses = []string{answer.Address}
				}
				seen := make(map[netip.Addr]bool)
				for _, text := range addresses {
					ip := net.ParseIP(text)
					addr, ok := netip.AddrFromSlice(ip)
					if !ok || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || seen[addr] || (record == dns.RecordA) != (ip.To4() != nil) {
						continue
					}
					seen[addr] = true
					batch.addresses = append(batch.addresses, ip)
					if len(batch.addresses) == maxTargetAddressesPerFamily {
						break
					}
				}
				if len(batch.addresses) == 0 {
					batch.err = fmt.Errorf("no usable %s target address", record)
				}
			}
			select {
			case batches <- batch:
			case <-ctx.Done():
			}
		}(record)
	}
	results := make(chan targetDialResult)
	active := 0
	lastAttempt := time.Time{}
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	var failures []error
	launch := func() {
		ip := queue[0]
		queue = queue[1:]
		if !evidence.begin(scheduler, adapter, networkForIP("tcp", ip)) {
			failures = append(failures, errTCPDeferred)
			return
		}
		active++
		lastAttempt = time.Now()
		go func() {
			outcome := s.dialTarget(ctx, adapter, ip, port, tune)
			select {
			case results <- outcome:
			case <-ctx.Done():
				if outcome.connection != nil {
					outcome.connection.Close()
				}
			}
		}()
	}
	for resolving > 0 || active > 0 || len(queue) > 0 || len(deferred) > 0 {
		if resolving == 0 && active == 0 && len(queue) == 0 {
			queue, deferred = deferred, nil
		}
		var tick <-chan time.Time
		// Reserve the second socket while another DNS family or NAT64 is
		// pending; two blackholed same-family addresses must not starve it.
		if len(queue) > 0 && active < 2 && (active == 0 || resolving == 0) {
			wait := time.Until(lastAttempt.Add(connectionAttemptDelay))
			if active == 0 || wait <= 0 {
				launch()
				continue
			}
			if timer == nil {
				timer = time.NewTimer(wait)
			} else {
				timer.Reset(wait)
			}
			tick = timer.C
		}
		select {
		case batch := <-batches:
			resolving--
			if batch.err != nil {
				failures = append(failures, batch.err)
			}
			// Put the newly available family first instead of exhausting one
			// family's list before giving the other family a chance.
			if len(batch.addresses) > 0 && !scheduler.health.familyAvailable(adapter, networkForIP("tcp", batch.addresses[0])) {
				deferred = append(deferred, batch.addresses...)
			} else {
				queue = append(batch.addresses, queue...)
			}
		case result := <-results:
			active--
			connection, err := result.finish(ctx, adapter, scheduler, tune, evidence)
			if err == nil {
				return connection, nil
			}
			failures = append(failures, err)
		case <-tick:
			launch()
		case <-ctx.Done():
			return nil, errors.Join(append(failures, ctx.Err())...)
		}
		if requestNAT64 != nil && active == 0 && len(queue) == 0 && resolving == 1 {
			select {
			case requestNAT64 <- struct{}{}:
			default:
			}
		}
		if tick != nil && !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
	if len(failures) == 0 {
		return nil, errors.New("no target address matches the selected adapter")
	}
	return nil, errors.Join(failures...)
}
