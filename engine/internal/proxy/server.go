package proxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/dns"
)

type Server struct {
	limits           map[string]*appPacer
	cdn              *steamCDN
	config           Config
	tcpTuningMode    tcpTuningMode
	udpTuningMode    udpTuningMode
	udpPerformance   *performanceTable
	performance      *performanceTable
	scheduler        *scheduler
	schedulers       map[string]*scheduler
	health           *healthTable
	registry         *registry
	resolver         *dns.Resolver
	dialTCP          func(context.Context, *net.Dialer, string) (net.Conn, error)
	dialUDP          func(context.Context, *net.Dialer, string) (net.Conn, error)
	listenTCP        func(string, string) (net.Listener, error)
	listenUDP        func(string, *net.UDPAddr) (*net.UDPConn, error)
	udpFlowLimit     int
	udpIdleTimeout   time.Duration
	udpSweepInterval time.Duration

	mu                        sync.RWMutex
	ctx                       context.Context
	cancel                    context.CancelFunc
	listeners                 []net.Listener
	endpoints                 Endpoints
	running                   bool
	drained                   chan struct{}
	wg                        sync.WaitGroup
	dnsFallbackHandler        func(dns.FallbackEvent)
	connectFailureHandler     func(string)
	lastConnectFailureLog     time.Time
	suppressedConnectFailures uint64
}

func (s *Server) SetConnectFailureHandler(handler func(string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connectFailureHandler = handler
}

// Keep raw adapter/dial errors available to support logs without flooding the
// event transport when many applications retry together.
func (s *Server) reportConnectFailure(channel, target string, err error, reply byte) {
	s.mu.Lock()
	handler := s.connectFailureHandler
	if handler == nil {
		s.mu.Unlock()
		return
	}
	if time.Since(s.lastConnectFailureLog) < time.Second {
		s.suppressedConnectFailures++
		s.mu.Unlock()
		return
	}
	suppressed := s.suppressedConnectFailures
	s.suppressedConnectFailures = 0
	s.lastConnectFailureLog = time.Now()
	s.mu.Unlock()
	handler(fmt.Sprintf("connect_failed channel=%q target=%q socks_reply=%d suppressed=%d error=%v", channel, target, reply, suppressed, err))
}

func New(config Config) (*Server, error) {
	normalized, err := normalizeConfig(config)
	if err != nil {
		return nil, err
	}
	health := newHealthTableConfigured(
		normalized.Adapters,
		*normalized.DomainIsolation,
		*normalized.DomainIsolationExpiry,
		normalized.DomainQuarantines,
	)
	server := &Server{
		config:        normalized,
		tcpTuningMode: tcpTuningModeFromEnvironment(),
		udpTuningMode: udpTuningModeFromEnvironment(),
		scheduler:     newScheduler(normalized.Adapters, normalized.Weighted, health),
		schedulers:    make(map[string]*scheduler, len(normalized.Channels)),
		health:        health,
		registry:      newRegistry(normalized.Adapters),
	}
	for _, channel := range normalized.Channels {
		if channel.Name == ChannelDirect {
			continue
		}
		if channel.Name == ChannelAggregation {
			server.scheduler = newScheduler(adaptersForChannel(normalized.Adapters, channel), normalized.Weighted, health)
			server.schedulers[channel.Name] = server.scheduler
			continue
		}
		server.schedulers[channel.Name] = newScheduler(
			adaptersForChannel(normalized.Adapters, channel),
			normalized.Weighted,
			health,
		)
	}
	server.initLocalPolicy()
	server.performance = newPerformanceTable()
	server.performance.demandRates = demandReferences(normalized.Local.Links)
	server.performance.disableStartup = normalized.Local.DisableStartup
	server.performance.reuseRecent = normalized.Local.ReuseRecent
	server.udpPerformance = newUDPPerformanceTable()
	server.scheduler.setLatency(newLatencyTable())
	if normalized.Local.GameMode {
		// Only the shared pool opts in. Explicit NIC channels retain their binding.
		server.scheduler.game = server.scheduler.latency
	}
	server.scheduler.setStrategy(normalized.Strategy)
	server.scheduler.performance = server.performance
	server.scheduler.udpPerformance = server.udpPerformance
	for _, scheduler := range server.schedulers {
		scheduler.performance = server.performance
		scheduler.udpPerformance = server.udpPerformance
	}
	server.dialTCP = func(
		ctx context.Context,
		dialer *net.Dialer,
		target string,
	) (net.Conn, error) {
		network := "tcp4"
		if local, ok := dialer.LocalAddr.(*net.TCPAddr); ok && local.IP.To4() == nil {
			network = "tcp6"
		}
		return dialer.DialContext(ctx, network, target)
	}
	server.listenTCP = net.Listen
	server.dialUDP = func(
		ctx context.Context,
		dialer *net.Dialer,
		target string,
	) (net.Conn, error) {
		network := "udp4"
		if local, ok := dialer.LocalAddr.(*net.UDPAddr); ok && local.IP.To4() == nil {
			network = "udp6"
		}
		return dialer.DialContext(ctx, network, target)
	}
	server.listenUDP = net.ListenUDP
	server.udpFlowLimit = defaultUDPFlowLimit
	server.udpIdleTimeout = defaultUDPFlowIdleTimeout
	server.udpSweepInterval = defaultUDPFlowSweepInterval
	return server, nil
}

func (s *Server) Start() (Endpoints, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return s.endpoints, nil
	}

	if s.drained != nil {
		select {
		case <-s.drained:
			if len(s.listeners) != 0 {
				return Endpoints{}, errors.New("proxy still owns listeners from the previous run")
			}
			s.drained = nil
		default:
			return Endpoints{}, errors.New("proxy is still stopping")
		}
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	resolver, err := dns.New(s.ctx, s.config.DNS, s.dialDNS)
	if err != nil {
		s.cancel()
		return Endpoints{}, fmt.Errorf("create DNS resolver: %w", err)
	}
	resolver.SetFallbackHandler(s.dnsFallbackHandler)
	s.resolver = resolver
	s.cdn = newSteamCDN(s.ctx, s.config.SteamCDNEnabled)

	if len(s.config.Channels) > 0 {
		return s.startChannelListeners()
	}
	socks, err := s.listenTCP("tcp4", listenAddress(s.config.ListenHost, s.config.SOCKSPort))
	if err != nil {
		s.cancel()
		s.resolver = nil
		return Endpoints{}, fmt.Errorf("listen SOCKS: %w", err)
	}
	httpListener, err := s.listenTCP("tcp4", listenAddress(s.config.ListenHost, s.config.HTTPPort))
	if err != nil {
		_ = socks.Close()
		s.cancel()
		s.resolver = nil
		return Endpoints{}, fmt.Errorf("listen HTTP: %w", err)
	}
	s.listeners = []net.Listener{socks, httpListener}
	s.endpoints = Endpoints{
		SOCKS: socks.Addr().String(),
		HTTP:  httpListener.Addr().String(),
	}
	s.startWorkers()
	s.wg.Add(2)
	go s.acceptLoop(socks, "socks5", "")
	go s.acceptLoop(httpListener, "http", "")
	return s.endpoints, nil
}

func (s *Server) startChannelListeners() (Endpoints, error) {
	listeners := make([]net.Listener, 0, len(s.config.Channels))
	endpoints := make(map[string]string, len(s.config.Channels))
	for _, channel := range s.config.Channels {
		listener, err := s.listenTCP(
			"tcp4",
			listenAddress(s.config.ListenHost, channel.Port),
		)
		if err != nil && channel.Port != 0 {
			listener, err = s.listenTCP("tcp4", listenAddress(s.config.ListenHost, 0))
		}
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			s.cancel()
			s.resolver = nil
			return Endpoints{}, fmt.Errorf("listen channel %q: %w", channel.Name, err)
		}
		listeners = append(listeners, listener)
		endpoints[channel.Name] = listener.Addr().String()
	}
	s.listeners = listeners
	s.endpoints = Endpoints{Channels: endpoints}
	s.startWorkers()
	for index, listener := range listeners {
		channel := s.config.Channels[index].Name
		s.wg.Add(1)
		go s.acceptLoop(listener, "socks5", channel)
	}
	return s.endpoints, nil
}

// Called under mu, only once all listeners have been acquired.
func (s *Server) startWorkers() {
	s.running = true
	s.wg.Add(1)
	go func(ctx context.Context) { defer s.wg.Done(); s.scheduler.latency.run(ctx, s.scheduler) }(s.ctx)
	s.wg.Add(1)
	go func(ctx context.Context) { defer s.wg.Done(); s.performance.run(ctx, s.scheduler.expireTargets) }(s.ctx)
	s.wg.Add(1)
	go func(ctx context.Context) { defer s.wg.Done(); s.udpPerformance.run(ctx, nil) }(s.ctx)
}

func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	first := s.running
	if first {
		s.running = false
		s.drained = make(chan struct{})
		if s.cancel != nil {
			s.cancel()
		}
	}
	drained := s.drained
	if drained == nil {
		s.mu.Unlock()
		return nil
	}
	// A failed Close can leave Accept blocked. Keep that listener for a
	// retry, but never start a second waiter or reuse wg before it drains.
	var closeErrors []error
	var remaining []net.Listener
	for _, listener := range s.listeners {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			closeErrors = append(closeErrors, err)
			remaining = append(remaining, listener)
		}
	}
	s.listeners = remaining
	s.mu.Unlock()

	if first {
		s.registry.CloseAll()
		go func() {
			s.wg.Wait()
			close(drained)
		}()
	}
	if err := errors.Join(closeErrors...); err != nil {
		return err
	}
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("stop proxy: %w", ctx.Err())
	}
}

func (s *Server) Running() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.running
}

func (s *Server) Endpoints() Endpoints {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.endpoints
}

// StartedAt is immutable for the lifetime of the registry. Returning the same
// value as telemetry avoids computing a full snapshot just to acknowledge Start.
func (s *Server) StartedAt() time.Time { return s.registry.startedAt }

// UpdateDomainQuarantines applies a live quarantine change without restarting.
func (s *Server) UpdateDomainQuarantines(update DomainQuarantineUpdate) {
	s.health.updateDomainQuarantines(update)
}

func (s *Server) Snapshot(includeConnections bool) TelemetrySnapshot {
	result := s.registry.Snapshot(includeConnections)
	domainExpiry := s.health.domainExpiryEnabled()
	result.DomainIsolationExpiry = &domainExpiry
	result.Scheduling = s.scheduler.performanceSnapshot()
	result.TCPProfile = s.tcpProfileName()
	result.UDPProfile = s.udpProfileName()
	result.SteamCDN = s.cdn.snapshot()
	health, quarantines := s.health.snapshot()
	for index := range result.Adapters {
		telemetry := result.Adapters[index]
		if link := s.scheduler.links[telemetry.Name]; link != nil {
			result.Adapters[index].Quota = link.exhausted(time.Now())
		}
		adapter := Adapter{Name: telemetry.Name, SourceIP: telemetry.SourceIP, IfIndex: telemetry.IfIndex, SourceIPv6: telemetry.SourceIPv6, IPv6IfIndex: telemetry.IPv6IfIndex}
		result.Adapters[index].IPv4Health = s.health.familySnapshot(adapter, "tcp4")
		result.Adapters[index].IPv6Health = s.health.familySnapshot(adapter, "tcp6")
		item := health[result.Adapters[index].Name]
		result.Adapters[index].HealthState = item.State
		result.Adapters[index].ConsecutiveFailures = item.ConsecutiveFailures
		result.Adapters[index].HealthSuccesses = item.Successes
		result.Adapters[index].HealthFailures = item.Failures
		result.Adapters[index].DomainQuarantines = item.DomainQuarantines
		result.Adapters[index].LastSuccessAt = timePointer(item.LastSuccessAt)
		result.Adapters[index].LastFailureAt = timePointer(item.LastFailureAt)
		result.Adapters[index].CooldownUntil = timePointer(item.CooldownUntil)
	}
	result.HealthChanges = s.health.recentChanges()
	result.DomainQuarantines = make(
		[]DomainQuarantineTelemetry,
		0,
		len(quarantines),
	)
	for _, quarantine := range quarantines {
		result.DomainQuarantines = append(
			result.DomainQuarantines,
			DomainQuarantineTelemetry{
				Adapter:   quarantine.Adapter,
				Domain:    quarantine.Domain,
				Evidence:  quarantine.Evidence,
				ExpiresAt: quarantine.ExpiresAt,
			},
		)
	}
	s.mu.RLock()
	resolver := s.resolver
	s.mu.RUnlock()
	if resolver != nil {
		status := resolver.Status()
		result.DNS = &status
	}
	return result
}

func timePointer(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	result := value
	return &result
}

func (s *Server) DNSStatus() (dns.Status, bool) {
	s.mu.RLock()
	resolver := s.resolver
	running := s.running
	s.mu.RUnlock()
	if resolver == nil || !running {
		return dns.Status{}, false
	}
	return resolver.Status(), true
}

func (s *Server) ResolveDNS(
	ctx context.Context,
	domain string,
	adapterName string,
	recordType dns.RecordType,
	bootstrap ...bool,
) (dns.Result, error) {
	resolver, selected, err := s.dnsResolverAdapter(adapterName)
	if err != nil {
		return dns.Result{}, err
	}
	if recordType == "" && selected.SourceIP == "" {
		result, err := resolver.Resolve(ctx, dns.Query{Domain: domain, RecordType: dns.RecordAAAA, Binding: adapterDNSBinding(*selected), LegacyDNS: len(bootstrap) > 0 && bootstrap[0]})
		if err == nil || ctx.Err() != nil {
			return result, err
		}
		recordType = dns.RecordA
	}
	return resolver.Resolve(ctx, dns.Query{Domain: domain, RecordType: recordType, Binding: adapterDNSBinding(*selected), LegacyDNS: len(bootstrap) > 0 && bootstrap[0]})
}

func (s *Server) StartDNSDoHRelay(adapterName string, endpoint dns.Endpoint) (string, error) {
	resolver, adapter, err := s.dnsResolverAdapter(adapterName)
	if err != nil {
		return "", err
	}
	return resolver.StartDoHRelay(adapterDNSBinding(*adapter), endpoint)
}

func (s *Server) dnsResolverAdapter(adapterName string) (*dns.Resolver, *Adapter, error) {
	s.mu.RLock()
	resolver := s.resolver
	running := s.running
	s.mu.RUnlock()
	if resolver == nil || !running {
		return nil, nil, fmt.Errorf("proxy engine is not running")
	}
	var selected *Adapter
	adapters := s.scheduler.snapshot().Adapters
	for index := range adapters {
		adapter := &adapters[index]
		if adapterName == "" || adapter.Name == adapterName {
			selected = adapter
			break
		}
	}
	// Explicit NIC channels keep their startup bindings when the aggregation
	// pool changes. Keep those bindings addressable by named DNS queries too.
	if selected == nil && adapterName != "" {
		for index := range s.config.Adapters {
			if s.config.Adapters[index].Name == adapterName {
				selected = &s.config.Adapters[index]
				break
			}
		}
	}
	if selected == nil {
		return nil, nil, fmt.Errorf("unknown adapter %q", adapterName)
	}
	return resolver, selected, nil
}

func (s *Server) SetDNSFallbackHandler(handler func(dns.FallbackEvent)) {
	s.mu.Lock()
	s.dnsFallbackHandler = handler
	resolver := s.resolver
	s.mu.Unlock()
	if resolver != nil {
		resolver.SetFallbackHandler(handler)
	}
}

func (s *Server) dialDNS(
	ctx context.Context,
	network string,
	address string,
	binding dns.Binding,
) (net.Conn, error) {
	adapter := Adapter{
		Name:        binding.Name,
		SourceIP:    binding.SourceIP,
		IfIndex:     binding.IfIndex,
		SourceIPv6:  binding.SourceIPv6,
		IPv6IfIndex: binding.IPv6IfIndex,
	}
	dialer, err := boundNetworkDialer(adapter, s.config.DNS.QueryTimeout, network)
	if err != nil {
		return nil, err
	}
	return dialer.DialContext(ctx, network, address)
}

func (s *Server) acceptLoop(listener net.Listener, protocol string, channel string) {
	defer s.wg.Done()
	// Windows listeners surface aborted client connections (connect followed
	// by an immediate RST) as Accept errors. Proxy workloads produce them in
	// bursts, so back off instead of spinning on a ready-to-fail socket.
	var acceptBackoff time.Duration
	for {
		client, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select {
			case <-s.ctx.Done():
				return
			default:
			}
			if acceptBackoff == 0 {
				acceptBackoff = time.Millisecond
			} else if acceptBackoff < 100*time.Millisecond {
				acceptBackoff *= 2
			}
			timer := time.NewTimer(acceptBackoff)
			select {
			case <-s.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		acceptBackoff = 0
		_ = client.SetDeadline(time.Time{})
		if s.shouldTuneTCP(channel) {
			tuneTCPConnection(client)
		}
		s.mu.RLock()
		if !s.running {
			s.mu.RUnlock()
			_ = client.Close()
			return
		}
		session := s.registry.Begin(protocol, channel, client)
		s.wg.Add(1)
		s.mu.RUnlock()
		go s.handleClient(protocol, client, session)
	}
}

func (s *Server) handleClient(protocol string, client net.Conn, session *connection) {
	defer s.wg.Done()
	defer client.Close()
	defer func() {
		if session.cdnTrial {
			s.cdn.releaseTrial(session.cdnKey, session.cdnGeneration)
		}
	}()
	defer s.registry.Finish(session)

	if protocol == "socks5" {
		// SOCKS may peek at a full Steam HTTP header or TLS ClientHello.
		s.handleSOCKS(bufio.NewReaderSize(client, steamSniffLimit), client, session)
	} else {
		// readHTTPHeader assembles fragments up to its own limit.
		s.handleHTTP(bufio.NewReader(client), client, session)
	}
}

// Ordinary SOCKS and HTTP use the live pool. Named channels retain their
// own bindings, shared between TCP and UDP.
func (s *Server) schedulerForChannel(channel string) *scheduler {
	if channel == "" {
		return s.scheduler
	}
	return s.schedulers[channel]
}

func (s *Server) connect(session *connection, target string) (net.Conn, Adapter, error) {
	if session.channel == ChannelDirect {
		ctx, cancel := context.WithTimeout(s.ctx, s.config.ConnectTimeout)
		defer cancel()
		upstream, err := s.dialDirectTCP(ctx, target)
		if err != nil {
			return nil, Adapter{}, err
		}
		s.registry.AttachDirect(session, upstream, target)
		return upstream, Adapter{}, nil
	}
	channelScheduler := s.schedulerForChannel(session.channel)
	if channelScheduler == nil {
		return nil, Adapter{}, fmt.Errorf("unknown channel %q", session.channel)
	}
	upstream, adapter, err := s.dialUpstream(
		s.ctx,
		target,
		channelScheduler,
		session.channel != "",
		s.shouldTuneTCP(session.channel),
	)
	if err != nil {
		return nil, Adapter{}, err
	}
	s.registry.Attach(session, upstream, target, adapter)
	return upstream, adapter, nil
}

func (s *Server) dialDirectTCP(ctx context.Context, target string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return nil, fmt.Errorf("direct target: %w", err)
	}
	dialer := &net.Dialer{Timeout: s.config.ConnectTimeout}
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		dialer.LocalAddr = &net.TCPAddr{IP: net.IPv6unspecified}
	}
	if s.tcpTuningMode == tcpTuningForce {
		enableTCPDialerTuning(dialer)
	}
	connection, err := s.dialTCP(ctx, dialer, target)
	if err != nil {
		return nil, fmt.Errorf("direct connect: %w", err)
	}
	if s.tcpTuningMode == tcpTuningForce {
		tuneTCPConnection(connection)
	}
	return connection, nil
}

func (s *Server) relay(clientReader io.Reader, client net.Conn, upstream net.Conn, session *connection) {
	s.relayTransfers(client, upstream, session,
		func(writer io.Writer) error { return copyTunnel(writer, clientReader) },
		func(writer io.Writer) error { return copyTunnel(writer, upstream) })
}

// A FIN would turn a truncated close-delimited response into a success.
// An abortive close can discard queued bytes (especially on Windows). Give
// the local receiver a bounded chance to consume the last successful write.
func closeFailedTunnel(ctx context.Context, client net.Conn, failure *tunnelFailure) {
	defer client.Close()
	tcp, ok := client.(*net.TCPConn)
	if !ok || !failure.reading || errors.Is(failure, net.ErrClosed) ||
		errors.Is(failure, context.Canceled) || errors.Is(failure, context.DeadlineExceeded) ||
		errors.Is(failure, os.ErrDeadlineExceeded) {
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(50 * time.Millisecond):
		if ctx.Err() == nil {
			_ = tcp.SetLinger(0)
		}
	}
}

// HTTP framing and byte tunnels share the same accounting and CDN observation
// boundary. Transfers may finish at a message boundary rather than TCP EOF.
func (s *Server) relayTransfers(client net.Conn, upstream net.Conn, session *connection,
	upload, download func(io.Writer) error,
) {
	if session.cdnObserver == nil {
		session.cdnObserver = s.newSteamObserver(session)
	}
	defer session.cdnObserver.close()
	if session.cdnKey.domain != "" {
		s.cdn.trafficChange(session.cdnKey, session.cdnGeneration, 1, 0, false, session.cdnTrial)
		defer s.cdn.trafficChange(session.cdnKey, session.cdnGeneration, -1, 0, false, session.cdnTrial)
	}
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	var clientAborted atomic.Bool
	paceCtx := ctx
	stopPacing := context.CancelFunc(func() {})
	if session.limit != nil {
		paceCtx, stopPacing = context.WithCancel(ctx)
		defer stopPacing()
	} else if tracked, ok := upstream.(*leasedConn); ok {
		tracked.lease.trackUpload(&session.bytesUp)
	}
	var relay sync.WaitGroup
	relay.Add(2)
	go func() {
		defer relay.Done()
		var writer io.Writer = upstream
		if session.cdnObserver != nil {
			writer = steamObserverWriter{Writer: upstream, observer: session.cdnObserver, up: true}
		}
		if limit := session.limit; limit != nil {
			writer = pacedWriter{paceCtx, &limit.up, writer}
		}
		err := upload(accountingWriter{
			Writer: writer,
			add:    func(amount uint64) { s.registry.AddUp(session, amount) },
		})
		if failure, ok := err.(*tunnelFailure); ok && failure.reading {
			// A client reset, unlike a half-close, cannot receive a reply.
			clientAborted.Store(true)
			stopPacing()
			_ = upstream.Close()
			return
		}
		closeWrite(upstream)
	}()
	go func() {
		defer relay.Done()
		sampleAt := time.Now()
		sampleIdle := session.cdnObserver.idleTime(sampleAt)
		var sampleBytes uint64
		effectiveRecorded := false
		var transferBytes uint64
		var blocked time.Duration
		var clientWriteFailed bool
		observe := func() {
			now := time.Now()
			idle := session.cdnObserver.idleTime(now)
			if session.cdnKey.domain != "" {
				elapsed := steamActiveElapsed(sampleAt, now, sampleIdle, idle)
				if elapsed > 0 && blocked < elapsed/2 {
					s.cdn.observeTransfer(session.cdnKey, session.cdnGeneration, sampleBytes, elapsed, session)
				} else if elapsed > 0 {
					s.cdn.note(session.cdnGeneration, session.cdnKey.domain, session.cdnKey.adapter, session.cdnKey.ip, "client_backpressure")
				}
				blocked = 0
			}
			sampleAt, sampleIdle, sampleBytes = now, idle, 0
		}
		defer observe()
		var writer io.Writer = client
		if session.cdnKey.domain != "" {
			writer = steamTimedWriter{Writer: steamObserverWriter{Writer: client, observer: session.cdnObserver}, blocked: &blocked, failed: &clientWriteFailed}
		}
		if limit := session.limit; limit != nil {
			// The application ceiling is not a sample of network capacity.
			writer = pacedWriter{paceCtx, &limit.down, writer}
		} else if tracked, ok := upstream.(*leasedConn); ok {
			writer = performanceWriter{writer: writer, lease: tracked.lease}
		}
		copyErr := download(accountingWriter{
			Writer: writer,
			add: func(amount uint64) {
				s.registry.AddDown(session, amount)
				if session.cdnKey.domain != "" {
					s.cdn.trafficChange(session.cdnKey, session.cdnGeneration, 0, amount, false, session.cdnTrial)
					sampleBytes += amount
					transferBytes += amount
					if session.cdnTrial && !effectiveRecorded && transferBytes >= 64*1024 {
						s.cdn.mu.Lock()
						if s.cdn.generation == session.cdnGeneration {
							s.cdn.effective++
						}
						s.cdn.mu.Unlock()
						effectiveRecorded = true
					}
					// Close a sample after one second of transfer; a mostly idle
					// keep-alive connection still reports within five seconds.
					if now := time.Now(); now.Sub(sampleAt) >= time.Second &&
						(now.Sub(sampleAt) >= 5*time.Second || steamActiveElapsed(sampleAt, now, sampleIdle, session.cdnObserver.idleTime(now)) >= time.Second) {
						observe()
					}
				}
			},
		})
		if clientAborted.Load() || ctx.Err() != nil {
			clientWriteFailed = true
		}
		if session.cdnKey.domain != "" {
			failed := steamUpstreamFailed(copyErr, clientWriteFailed, session.cdnResponseFailed) && session.cdnTrial
			s.cdn.accountTransfer(session.cdnKey, session.cdnGeneration, 0, 0, session.cdnTrial, failed)
			if clientWriteFailed {
				s.cdn.note(session.cdnGeneration, session.cdnKey.domain, session.cdnKey.adapter, session.cdnKey.ip, "client_write_closed")
			}
			// A client cancellation is neither a successful transfer nor proof of
			// CDN failure. Explicit invalid upstream responses still count.
			if !clientWriteFailed || failed {
				s.cdn.finishTransfer(session.cdnKey, session.cdnGeneration, transferBytes, failed)
			}
		}
		if failure, ok := copyErr.(*tunnelFailure); ok {
			stopPacing()
			_ = upstream.SetWriteDeadline(time.Now())
			if clientAborted.Load() {
				_ = client.Close()
			} else {
				closeFailedTunnel(ctx, client, failure)
			}
			return
		}
		closeWrite(client)
	}()
	relay.Wait()
	_ = upstream.Close()
}

type accountingWriter struct {
	io.Writer
	add func(uint64)
}

func (w accountingWriter) Write(payload []byte) (int, error) {
	written, err := w.Writer.Write(payload)
	if written > 0 {
		w.add(uint64(written))
	}
	return written, err
}

func closeWrite(connection net.Conn) {
	if tcp, ok := connection.(interface{ CloseWrite() error }); ok {
		_ = tcp.CloseWrite()
	}
}

func listenAddress(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

type steamTimedWriter struct {
	io.Writer
	blocked *time.Duration
	failed  *bool
}

func steamUpstreamFailed(copyErr error, clientWriteFailed, responseFailed bool) bool {
	return responseFailed || copyErr != nil && !clientWriteFailed
}

func (w steamTimedWriter) Write(p []byte) (int, error) {
	start := time.Now()
	n, e := w.Writer.Write(p)
	if w.failed != nil && (e != nil || n != len(p)) {
		*w.failed = true
	}
	elapsed := time.Since(start)
	if elapsed > 20*time.Millisecond {
		*w.blocked += elapsed
	}
	return n, e
}

// InitialBindings returns the validated source addresses and interface
// indices used by listeners. The initial set also contains explicit exits
// that are outside the aggregation scheduler.
func (s *Server) InitialBindings() []Adapter {
	entries := append([]Adapter(nil), s.config.Adapters...)
	for i := range entries {
		entries[i].DNSServers = append([]string(nil), entries[i].DNSServers...)
	}
	return entries
}
