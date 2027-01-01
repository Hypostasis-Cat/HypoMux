package proxy

import "time"

type familyHealthKey struct {
	binding bindingKey
	family  string
}

// One entry per live source binding. Keep binding failures separate
// from TCP evidence, but share the hot-path lookup and lifetime.
type familyHealth struct {
	binding FamilyHealthSnapshot
	tcpPath
}

type FamilyHealthSnapshot struct {
	TCP                 *TCPPathStatus `json:"tcp,omitempty"`
	State               string         `json:"state"`
	Successes           uint64         `json:"successes"`
	Failures            uint64         `json:"failures"`
	ConsecutiveFailures int            `json:"consecutive_failures"`
	CooldownUntil       time.Time      `json:"cooldown_until,omitempty"`
}

func networkFamily(network string) string {
	if len(network) > 0 && network[len(network)-1] == '6' {
		return "ipv6"
	}
	return "ipv4"
}

func (h *healthTable) bindingAvailable(a Adapter, network string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.families[familyHealthKey{performanceKey(a), networkFamily(network)}]
	return p != nil && !p.binding.CooldownUntil.After(h.now())
}

func (h *healthTable) familyAvailable(a Adapter, network string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := familyHealthKey{performanceKey(a), networkFamily(network)}
	now := h.now()
	p := h.families[key]
	return p != nil && !p.binding.CooldownUntil.After(now) && (network != "tcp4" && network != "tcp6" || !p.until.After(now))
}

func (h *healthTable) recordFamily(a Adapter, network string, success bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	k := familyHealthKey{performanceKey(a), networkFamily(network)}
	now := h.now()
	// Configuration owns binding lifetime. A late result for a retired
	// address must never evict evidence for its replacement.
	p := h.families[k]
	if p == nil {
		return
	}
	v := &p.binding
	if success {
		if network == "tcp4" || network == "tcp6" {
			// UDP writes do not prove that a TCP handshake works.
			h.tcpSuccessLocked(k, p, now)
		}
		if v.ConsecutiveFailures > 0 {
			h.changeLocked(k, "binding", TCPPathStatus{Phase: "normal", Reason: "connected"}, now, time.Time{})
		}
		v.Successes++
		v.ConsecutiveFailures = 0
		v.CooldownUntil = time.Time{}
	} else {
		v.Failures++
		if v.CooldownUntil.After(now) {
			return
		}
		v.ConsecutiveFailures++
		index := v.ConsecutiveFailures - 1
		if index >= len(adapterFailureBackoff) {
			index = len(adapterFailureBackoff) - 1
		}
		v.CooldownUntil = now.Add(adapterFailureBackoff[index])
		h.changeLocked(k, "binding", TCPPathStatus{Phase: "paused", Reason: "binding_unavailable", RetryAt: timePointer(v.CooldownUntil.UTC())}, now, time.Time{})
	}
}

func (h *healthTable) familySnapshot(a Adapter, network string) FamilyHealthSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	k := familyHealthKey{performanceKey(a), networkFamily(network)}
	var v FamilyHealthSnapshot
	now := h.now()
	if p := h.pathLocked(k, now); p != nil {
		v = p.binding
		if len(p.rounds) > 0 {
			status := p.status(now)
			v.TCP = &status
		}
	}
	v.State = "healthy"
	if !adapterSupportsNetwork(a, network) {
		v.State = "unavailable"
	} else if v.Successes == 0 && v.Failures == 0 {
		v.State = "unknown"
	} else if v.CooldownUntil.After(h.now()) {
		v.State = "cooldown"
	} else if v.ConsecutiveFailures > 0 {
		v.State = "probing"
	}
	return v
}
