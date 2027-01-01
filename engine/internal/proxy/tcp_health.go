package proxy

import (
	"slices"
	"time"
)

const (
	tcpRoundGap       = 500 * time.Millisecond
	tcpEvidenceTTL    = 30 * time.Second
	healthHistorySize = 32
)

// TCPPathStatus describes admission for new TCP handshakes. The address
// binding, UDP reachability and established streams have independent lives.
type TCPPathStatus struct {
	Phase        string     `json:"phase"`
	Reason       string     `json:"reason"`
	Rounds       int        `json:"rounds"`
	Failures     int        `json:"failures"`
	TargetGroups int        `json:"target_groups"` // Saturates at two.
	RetryAt      *time.Time `json:"retry_at,omitempty"`
}

// Changes are a bounded, replayable tail for clients sampling less often
// than a short backoff. No target or raw socket error crosses this boundary.
type HealthChange struct {
	Sequence   uint64    `json:"sequence"`
	At         time.Time `json:"at"`
	Adapter    string    `json:"adapter"`
	Family     string    `json:"family"`
	Transport  string    `json:"transport"`
	DurationMS int64     `json:"duration_ms,omitempty"`
	TCPPathStatus
}

func (h *healthTable) changeLocked(key familyHealthKey, transport string, status TCPPathStatus, now, timeStarted time.Time) {
	h.changeSeq++
	change := HealthChange{Sequence: h.changeSeq, At: now.UTC(), Adapter: key.binding.name, Family: key.family, Transport: transport, TCPPathStatus: status}
	if !timeStarted.IsZero() {
		change.DurationMS = max(0, now.Sub(timeStarted).Milliseconds())
	}
	if len(h.changes) == healthHistorySize {
		copy(h.changes, h.changes[1:])
		h.changes = h.changes[:healthHistorySize-1]
	}
	h.changes = append(h.changes, change)
}

func (h *healthTable) recentChanges() []HealthChange {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.changes)
}

type failureRound struct {
	start  time.Time
	groups [adapterTimeoutTargetThreshold]string
	count  int
}

type tcpPath struct {
	rounds         []failureRound
	success, until time.Time
	reason         string
	level          int
	// Set only by a real admitted request, never by candidate enumeration.
	trial   bool
	probing bool
}

func (h *healthTable) addPathsLocked(a Adapter) {
	for _, network := range []string{"tcp4", "tcp6"} {
		if !adapterSupportsNetwork(a, network) {
			continue
		}
		k := familyHealthKey{performanceKey(a), networkFamily(network)}
		if h.families[k] == nil {
			h.families[k] = &familyHealth{}
		}
	}
}

func (h *healthTable) retainPaths(adapters []Adapter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	keep := make(map[bindingKey]bool, len(adapters))
	for _, a := range adapters {
		keep[performanceKey(a)] = true
	}
	for k := range h.families {
		if !keep[k.binding] {
			delete(h.families, k)
		}
	}
}

// Rounds are sorted by dial start, not completion. Each pair of retained
// starts is at least 500 ms apart, bounding the history to 61 entries.
func (p *tcpPath) add(start time.Time, target string) {
	i := len(p.rounds)
	for i > 0 && start.Before(p.rounds[i-1].start) {
		i--
	}
	switch {
	case i > 0 && start.Sub(p.rounds[i-1].start) < tcpRoundGap:
		i--
	case i < len(p.rounds) && p.rounds[i].start.Sub(start) < tcpRoundGap:
		p.rounds[i].start = start
	default:
		p.rounds = slices.Insert(p.rounds, i, failureRound{start: start})
	}
	r := &p.rounds[i]
	r.count++
	if r.groups[0] == "" {
		r.groups[0] = target
	} else if r.groups[0] != target {
		r.groups[1] = target
	}
}

func (p *tcpPath) distinct() bool {
	for i := range p.rounds {
		if p.rounds[i].groups[1] != "" || p.rounds[i].groups[0] != p.rounds[0].groups[0] {
			return true
		}
	}
	return false
}

func (p *tcpPath) restricted() bool {
	return p.level > 0 || len(p.rounds) >= 2 && p.distinct()
}

func (p *tcpPath) status(now time.Time) TCPPathStatus {
	v := TCPPathStatus{Phase: "observing", Reason: p.reason, Rounds: len(p.rounds), TargetGroups: 1}
	for i := range p.rounds {
		v.Failures += p.rounds[i].count
	}
	if p.distinct() {
		v.TargetGroups = 2
	}
	switch {
	case p.until.After(now):
		v.Phase = "paused"
		v.RetryAt = timePointer(p.until.UTC())
	case p.level > 0:
		v.Phase = "probing"
	case p.restricted():
		v.Phase = "limited"
	}
	return v
}

func (h *healthTable) pathLocked(key familyHealthKey, now time.Time) *familyHealth {
	p := h.families[key]
	if p == nil || len(p.rounds) == 0 || p.until.After(now) {
		return p
	}
	expired := 0
	for expired < len(p.rounds) && now.Sub(p.rounds[expired].start) >= tcpEvidenceTTL {
		expired++
	}
	if expired > 0 {
		restricted := p.restricted()
		first := p.rounds[0].start
		p.rounds = slices.Delete(p.rounds, 0, expired)
		if !p.distinct() {
			p.level = 0
			p.until = time.Time{}
		}
		if restricted && !p.restricted() {
			h.changeLocked(key, "tcp", TCPPathStatus{Phase: "normal", Reason: "expired"}, now, first)
		}
	}
	if p.level > 0 && !p.probing {
		p.probing = true
		h.changeLocked(key, "tcp", p.status(now), now, p.rounds[0].start)
	}
	return p
}

func (h *healthTable) tcpSuccessLocked(k familyHealthKey, p *familyHealth, now time.Time) {
	if len(p.rounds) > 0 {
		if p.restricted() {
			v := p.status(now)
			v.Phase, v.Reason, v.RetryAt = "normal", "connected", nil
			h.changeLocked(k, "tcp", v, now, p.rounds[0].start)
		}
		p.tcpPath = tcpPath{trial: p.trial}
	}
	p.success = now
}

// Only compare attempts on the same actual family. A real successful dial
// invalidates older in-flight failures even if they finish much later.
func (h *healthTable) compareTCP(k familyHealthKey, attempt tcpObservation, target string, activity tcpActivity) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	p := h.pathLocked(k, now)
	if p == nil || attempt.path != p || attempt.reason == "" || target == "" ||
		attempt.start.Before(p.success) || now.Sub(attempt.start) >= tcpEvidenceTTL ||
		p.until.After(now) || attempt.start.Before(p.until) || (p.level > 0 && !attempt.trial) {
		return
	}
	wasRestricted := p.restricted()
	p.add(attempt.start, target)
	p.reason = attempt.reason
	if !p.restricted() {
		return
	}
	threshold := adapterTimeoutFailureThreshold
	if activity == tcpReceiving {
		threshold += 2
	}
	if activity == tcpUploading && now.Sub(p.rounds[0].start) <= 2*time.Second {
		threshold++
	}
	if p.level > 0 || len(p.rounds) >= threshold {
		p.probing = false
		p.until = now.Add(adapterFailureBackoff[min(p.level, len(adapterFailureBackoff)-1)])
		p.level = min(p.level+1, len(adapterFailureBackoff))
	} else if wasRestricted {
		return
	}
	h.changeLocked(k, "tcp", p.status(now), now, p.rounds[0].start)
}
