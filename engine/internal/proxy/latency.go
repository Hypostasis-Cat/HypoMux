package proxy

import (
	"context"
	"math"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/diagnostic"
)

const StrategyLatency = "latency-first"

// Reference RTT is only a fallback estimate, never a game RTT measurement.
var latencyReferences = [...]string{"223.5.5.5", "1.1.1.1"}
var latencyReferencesIPv6 = [...]string{"2400:3200::1", "2001:4860:4860::8888"}

const (
	latencyFreshness   = 8 * time.Second
	latencyTargetTTL   = 30 * time.Second
	latencyTargetLimit = 8
)

type latencySample struct {
	RTTMS     float64   `json:"rtt_ms"`
	JitterMS  float64   `json:"jitter_ms"`
	Loss      float64   `json:"probe_loss"`
	Samples   int       `json:"samples"`
	Failures  int       `json:"consecutive_failures"`
	Updated   time.Time `json:"updated_at"`
	LastReply time.Time `json:"last_reply_at"`
}

type latencyKey struct {
	binding bindingKey
	target  string
}
type latencyChoice struct {
	binding bindingKey
	since   time.Time
}
type latencyTable struct {
	mu      sync.Mutex
	values  map[latencyKey]latencySample
	targets map[netip.Addr]time.Time
	choices map[string]latencyChoice
	now     func() time.Time
	probe   func(context.Context, diagnostic.Config) diagnostic.Result
	reasons map[string]uint64
}

func newLatencyTable() *latencyTable {
	return &latencyTable{values: make(map[latencyKey]latencySample), targets: make(map[netip.Addr]time.Time), choices: make(map[string]latencyChoice), now: time.Now, probe: diagnostic.Run, reasons: make(map[string]uint64)}
}

func latencyAddress(target string) netip.Addr {
	if strings.Contains(target, ":") {
		if host, _, err := net.SplitHostPort(target); err == nil {
			target = host
		}
	}
	addr, _ := netip.ParseAddr(target)
	if addr.Zone() != "" {
		return netip.Addr{}
	}
	return addr.Unmap()
}

func latencyHost(target string) string {
	addr := latencyAddress(target)
	if !latencyWatchable(addr) {
		return ""
	}
	return addr.String()
}

// latencyWatchable mirrors the literal-address filter applied by latencyHost:
// only real unicast destination addresses are measured.
func latencyWatchable(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	return !addr.IsUnspecified() && !addr.IsMulticast() && !addr.IsLinkLocalUnicast()
}

func (p *latencyTable) watch(target string) {
	p.watchAddr(latencyAddress(target))
}

// watchAddr registers an already-parsed destination. It is the path taken once
// per inbound datagram, so it must not parse or allocate a string.
func (p *latencyTable) watchAddr(addr netip.Addr) {
	addr = addr.Unmap()
	if !latencyWatchable(addr) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.targets[addr]; !exists && len(p.targets) >= latencyTargetLimit {
		return
	}
	p.targets[addr] = p.now()
}

func (p *latencyTable) record(a Adapter, target string, result diagnostic.Result) {
	if result.Sent == 0 {
		return
	} // Unsupported platform/cancellation is not loss.
	p.mu.Lock()
	defer p.mu.Unlock()
	k := latencyKey{performanceKey(a), target}
	v := p.values[k]
	now := p.now()
	if now.Sub(v.Updated) > latencyFreshness {
		v = latencySample{}
	}
	loss := 1.0
	if result.Received > 0 {
		loss = 0
		rtt := float64(result.AvgLatencyMS)
		if v.LastReply.IsZero() {
			v.RTTMS = rtt
		} else {
			v.JitterMS += .25 * (math.Abs(rtt-v.RTTMS) - v.JitterMS)
			v.RTTMS += .25 * (rtt - v.RTTMS)
		}
		v.LastReply, v.Failures = now, 0
	} else {
		v.Failures++
	}
	if v.Samples == 0 {
		v.Loss = loss
	} else {
		v.Loss += .25 * (loss - v.Loss)
	}
	v.Samples++
	v.Updated = now
	p.values[k] = v
}

func (v latencySample) fresh(now time.Time) bool {
	return v.Samples >= 3 && now.Sub(v.Updated) <= latencyFreshness
}
func (v latencySample) score() float64 {
	if v.LastReply.IsZero() || v.Failures >= 3 {
		return math.Inf(1)
	}
	return v.RTTMS + 2*v.JitterMS + 400*v.Loss
}

// Compare the same probe destination across NICs; never mix game and reference
// scores, or interpret arbitrary encrypted UDP packet spacing as RTT.
func (p *latencyTable) selectAdapter(candidates []Adapter, target string) Adapter {
	a, _ := p.pick(candidates, target)
	return a
}

func (p *latencyTable) pick(candidates []Adapter, target string) (Adapter, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	addr := latencyAddress(target)
	host := ""
	if latencyWatchable(addr) {
		host = addr.String()
	}
	references := latencyReferences
	if addr.Is6() || (!addr.IsValid() && candidates[0].SourceIP == "") {
		references = latencyReferencesIPv6
	}
	sources := []string{host, references[0], references[1]}
	for _, source := range sources {
		if source == "" {
			continue
		}
		ready := true
		best, bestScore := candidates[0], math.Inf(1)
		for _, a := range candidates {
			v := p.values[latencyKey{performanceKey(a), source}]
			if !v.fresh(now) {
				ready = false
				break
			}
			if score := v.score(); score < bestScore {
				best, bestScore = a, score
			}
		}
		if !ready || math.IsInf(bestScore, 1) {
			continue
		}
		previous := p.choices[source]
		for _, a := range candidates {
			if performanceKey(a) != previous.binding {
				continue
			}
			oldScore := p.values[latencyKey{previous.binding, source}].score()
			// A failing incumbent bypasses hold-down. Small transient wins do not.
			if !math.IsInf(oldScore, 1) && (now.Sub(previous.since) < 10*time.Second || oldScore-bestScore < math.Max(8, oldScore*.15)) {
				best = a
			}
		}
		if performanceKey(best) != previous.binding {
			p.choices[source] = latencyChoice{performanceKey(best), now}
		}
		reason := "reference-estimate"
		if source == host {
			reason = "target-icmp"
		}
		p.reasons[reason]++
		return best, reason
	}
	p.reasons["learning-stable-fallback"]++
	return candidates[0], "learning-stable-fallback"
}

// Only repeated comparative failures on a previously responsive target count.
// ICMP blocked everywhere, stale probes and silent applications are not faults.
// host is the flow's canonical, validated IP without a port.
func (p *latencyTable) failedAgainst(current, alternative Adapter, host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if host == "" {
		return false
	}
	now := p.now()
	failed := func(source string) bool {
		a := p.values[latencyKey{performanceKey(current), source}]
		b := p.values[latencyKey{performanceKey(alternative), source}]
		return a.fresh(now) && b.fresh(now) && !a.LastReply.IsZero() && a.Failures >= 3 && b.Failures == 0 && now.Sub(b.LastReply) <= 3*time.Second
	}
	references := latencyReferences
	if strings.Contains(host, ":") {
		references = latencyReferencesIPv6
	}
	return failed(host) || (failed(references[0]) && failed(references[1]))
}

func (s *scheduler) selectForTarget(excluded map[string]struct{}, target string) (Adapter, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selectLocked(s.candidatesLocked(excluded, ""), target)
}

// watchLatency registers a destination for latency probing. It runs once per
// inbound UDP datagram, so it must not take the scheduler mutex: the published
// snapshot is read atomically and is nil unless latency-first is selected. The
// table keeps its own finer-grained lock.
func (s *scheduler) watchLatency(target string) {
	if table := s.latencyWatch.Load(); table != nil {
		table.watch(target)
	}
}

// watchLatencyAddr is the allocation-free entry point used by the datagram path:
// the destination is already parsed, so no host string is produced.
func (s *scheduler) watchLatencyAddr(addr netip.Addr) {
	if table := s.latencyWatch.Load(); table != nil {
		table.watchAddr(addr)
	}
}

func (s *scheduler) latencyFailover(current Adapter, dst netip.AddrPort, host string) bool {
	addr := dst.Addr()
	if s.udpLatency(dst.Port()) == nil || !latencyWatchable(addr) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	table := s.udpLatency(dst.Port())
	if table == nil {
		return false
	}
	network := "udp4"
	if addr.Is6() {
		network = "udp6"
	}
	for _, other := range s.candidatesLocked(map[string]struct{}{current.Name: {}}, "") {
		if adapterSupportsNetwork(other, network) && table.failedAgainst(current, other, host) {
			return true
		}
	}
	return false
}

func (p *latencyTable) run(ctx context.Context, scheduler *scheduler) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		p.round(ctx, scheduler)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (p *latencyTable) round(ctx context.Context, s *scheduler) {
	cfg := s.snapshot()
	if (cfg.Strategy != StrategyLatency && s.game == nil) || ctx.Err() != nil {
		return
	}
	now := p.now()
	pool := s.probePool(cfg.Adapters, now)
	adapters := pool.adapters
	p.mu.Lock()
	targets := append([]string(nil), latencyReferences[:]...)
	keep := map[string]bool{latencyReferences[0]: true, latencyReferences[1]: true}
	targets = append(targets, latencyReferencesIPv6[:]...)
	keep[latencyReferencesIPv6[0]], keep[latencyReferencesIPv6[1]] = true, true
	for addr, seen := range p.targets {
		host := addr.String()
		if now.Sub(seen) > latencyTargetTTL {
			delete(p.targets, addr)
			delete(p.choices, host)
			continue
		}
		if !keep[host] {
			targets = append(targets, host)
			keep[host] = true
		}
	}
	bindings := make(map[bindingKey]bool, len(adapters))
	for _, a := range adapters {
		bindings[performanceKey(a)] = true
	}
	for k := range p.values {
		if !bindings[k.binding] || !keep[k.target] {
			delete(p.values, k)
		}
	}
	skip := p.standbySkipsLocked(pool, now)
	p.mu.Unlock()
	if len(adapters) == 0 {
		return
	}
	// Bounded workers and per-probe deadlines; all probes join before shutdown.
	type job struct {
		adapter Adapter
		target  string
	}
	jobs := make(chan job)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if ctx.Err() != nil {
					continue
				}
				source, index := j.adapter.SourceIP, j.adapter.IfIndex
				if ip := net.ParseIP(j.target); ip != nil && ip.To4() == nil {
					source, index = j.adapter.SourceIPv6, j.adapter.IPv6IfIndex
				}
				result := p.probe(ctx, diagnostic.Config{SourceIP: source, IfIndex: index, TargetIP: j.target, Count: 1, Timeout: 500 * time.Millisecond})
				if ctx.Err() == nil {
					p.record(j.adapter, j.target, result)
				}
			}
		}()
	}
	for _, target := range targets {
		for _, a := range adapters {
			if !adapterSupportsNetwork(a, networkForIP("tcp", net.ParseIP(target))) || skip[latencyKey{performanceKey(a), target}] {
				continue
			}
			select {
			case jobs <- job{a, target}:
			case <-ctx.Done():
			}
		}
	}
	close(jobs)
	wg.Wait()
}

type LatencyTelemetry struct {
	Adapter string `json:"adapter"`
	Target  string `json:"target"`
	Source  string `json:"source"`
	latencySample
}

func (p *latencyTable) snapshot(adapters []Adapter) ([]LatencyTelemetry, map[string]uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	items := make([]LatencyTelemetry, 0)
	for _, a := range adapters {
		for k, v := range p.values {
			if k.binding != performanceKey(a) {
				continue
			}
			source := "target-icmp"
			if k.target == latencyReferences[0] || k.target == latencyReferences[1] || k.target == latencyReferencesIPv6[0] || k.target == latencyReferencesIPv6[1] {
				source = "reference-estimate"
			}
			items = append(items, LatencyTelemetry{a.Name, k.target, source, v})
		}
	}
	reasons := make(map[string]uint64, len(p.reasons))
	for k, v := range p.reasons {
		reasons[k] = v
	}
	return items, reasons
}
