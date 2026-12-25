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
	gameRepeatMin      = 250 * time.Millisecond
	gameRepeatWindow   = 2 * time.Second
	gameTargetIdle     = 3 * time.Second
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
type pendingGameTarget struct {
	addr netip.Addr
	seen time.Time
}
type latencyTable struct {
	mu      sync.Mutex
	values  map[latencyKey]latencySample
	targets map[netip.Addr]time.Time
	pending [latencyTargetLimit]pendingGameTarget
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

func (p *latencyTable) watchAddr(addr netip.Addr) {
	p.watchTarget(addr, false)
}

// Only opted-in game traffic may reclaim an idle slot. Ordinary observations
// use the parsed address and do not allocate on the datagram path.
func (p *latencyTable) watchTarget(addr netip.Addr, game bool) {
	addr = addr.Unmap()
	if !latencyWatchable(addr) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	if _, exists := p.targets[addr]; !exists && len(p.targets) >= latencyTargetLimit {
		if !game || !p.reclaimGameTargetLocked(addr, now) {
			return
		}
	}
	p.targets[addr] = now
}

// Overflow addresses are never probed. Require a second observation over
// time, not a single burst of datagrams. Do not refresh the first timestamp
// on rapid repeats or a busy game could never qualify.
func (p *latencyTable) reclaimGameTargetLocked(addr netip.Addr, now time.Time) bool {
	entry := &p.pending[0]
	for i := range p.pending {
		slot := &p.pending[i]
		if slot.addr == addr {
			entry = slot
			break
		}
		if slot.seen.Before(entry.seen) {
			entry = slot
		}
	}
	age := now.Sub(entry.seen)
	if entry.addr != addr || age < 0 || age > gameRepeatWindow {
		*entry = pendingGameTarget{addr, now}
		return false
	}
	if age < gameRepeatMin {
		return false
	}
	var victim netip.Addr
	oldest := now.Add(-gameTargetIdle)
	for ip, seen := range p.targets {
		if seen.Before(oldest) || seen.Equal(oldest) && (!victim.IsValid() || ip.Less(victim)) {
			victim, oldest = ip, seen
		}
	}
	if !victim.IsValid() {
		return false
	}
	*entry = pendingGameTarget{}
	delete(p.targets, victim)
	// A later re-admission must build new evidence. Reference addresses
	// always have an independent sampling lifecycle.
	host := victim.String()
	if !latencyReference(host) {
		delete(p.choices, host)
		for k := range p.values {
			if k.target == host {
				delete(p.values, k)
			}
		}
	}
	return true
}

func latencyReference(host string) bool {
	return host == latencyReferences[0] || host == latencyReferences[1] ||
		host == latencyReferencesIPv6[0] || host == latencyReferencesIPv6[1]
}

func (p *latencyTable) record(a Adapter, target string, result diagnostic.Result) {
	if result.Sent == 0 {
		return
	} // Unsupported platform/cancellation is not loss.
	p.mu.Lock()
	defer p.mu.Unlock()
	// A game can reclaim a slot while the probe is waiting for its reply.
	// Never repopulate an evicted target from an earlier sampling round.
	if !latencyReference(target) {
		if _, watched := p.targets[latencyAddress(target)]; !watched {
			return
		}
	}
	p.recordLocked(a, target, result)
}

func (p *latencyTable) recordLocked(a Adapter, target string, result diagnostic.Result) {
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
	return p.pickTarget(candidates, target, false)
}

func (p *latencyTable) pickTarget(candidates []Adapter, target string, game bool) (Adapter, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	addr := latencyAddress(target)
	host := ""
	if latencyWatchable(addr) {
		host = addr.String()
	}
	references := latencyReferences
	if addr.Is6() || (!addr.IsValid() && candidates[0].SourceIP == "") {
		references = latencyReferencesIPv6
	}
	now := p.now()
	chosen, source := p.rankLocked(candidates, host, references, now)
	// One unmeasured NIC can make a new flow fall back to a failed NIC.
	// Check the provisional choice before committing any counter or hold-down.
	if game && host != "" && source != host && len(candidates) > 1 {
		v := p.values[latencyKey{performanceKey(chosen), host}]
		if !v.recentReply(now) {
			network := "udp4"
			if addr.Is6() {
				network = "udp6"
			}
			verified, direct := p.verifiedPeersLocked(candidates, chosen, host, network, now)
			if len(verified) > 0 {
				if !direct {
					host = ""
				}
				chosen, source = p.rankLocked(verified, host, references, now)
			}
		}
	}
	return chosen, p.commitChoiceLocked(chosen, source, host, now)
}

// Return the chosen adapter and actual probe source, or "" on cold fallback.
// Ranking must not modify the history of a provisional choice.
func (p *latencyTable) rankLocked(candidates []Adapter, host string, references [2]string, now time.Time) (Adapter, string) {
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
		return best, source
	}
	return candidates[0], ""
}

func (p *latencyTable) commitChoiceLocked(chosen Adapter, source, host string, now time.Time) string {
	reason := "learning-stable-fallback"
	if source != "" {
		k := performanceKey(chosen)
		if k != p.choices[source].binding {
			p.choices[source] = latencyChoice{k, now}
		}
		reason = "reference-estimate"
		if source == host {
			reason = "target-icmp"
		}
	}
	p.reasons[reason]++
	return reason
}

func (v latencySample) recentReply(now time.Time) bool {
	return !v.LastReply.IsZero() && v.Failures < 3 && now.Sub(v.LastReply) <= 3*time.Second
}

// Only repeated comparative failures on a previously responsive target count.
// ICMP blocked everywhere, stale probes and silent applications are not faults.
// host is the flow's canonical, validated IP without a port.
func (p *latencyTable) failedAgainst(current, alternative Adapter, host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.recoveryEvidenceLocked(current, alternative, host, p.now()) != ""
}

func (p *latencyTable) recoveryEvidenceLocked(current, alternative Adapter, host string, now time.Time) string {
	if host == "" {
		return ""
	}
	failed := func(source string) bool {
		a := p.values[latencyKey{performanceKey(current), source}]
		b := p.values[latencyKey{performanceKey(alternative), source}]
		return a.fresh(now) && b.fresh(now) && !a.LastReply.IsZero() && a.Failures >= 3 && b.Failures == 0 && b.recentReply(now)
	}
	references := latencyReferences
	if strings.Contains(host, ":") {
		references = latencyReferencesIPv6
	}
	if failed(host) {
		return "target-icmp"
	}
	// A healthy public reference cannot rehabilitate a peer that also
	// stopped answering the actual destination.
	peer := p.values[latencyKey{performanceKey(alternative), host}]
	if peer.fresh(now) && !peer.LastReply.IsZero() && peer.Failures >= 3 {
		return ""
	}
	if failed(references[0]) && failed(references[1]) {
		return "reference-estimate"
	}
	return ""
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
	pool := s.probePool(cfg.Adapters, now, s.game != nil && cfg.Strategy != StrategyLatency)
	adapters := pool.adapters
	p.mu.Lock()
	targets := append([]string(nil), latencyReferences[:]...)
	for i, slot := range p.pending {
		if slot.addr.IsValid() && now.Sub(slot.seen) > gameRepeatWindow {
			p.pending[i] = pendingGameTarget{}
		}
	}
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
	skip := p.standbySkipsLocked(pool, targets, now)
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
			if latencyReference(k.target) {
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
