package proxy

import (
	"errors"
	"net"
	"syscall"
	"time"
)

var errTCPDeferred = errors.New("another eligible TCP path is ready")

// Per logical upstream attempt. Only its owner (the result collector for
// Happy Eyeballs) touches these fields. An actual dial, not a DNS query,
// supplies the family used for comparison.
type tcpObservation struct {
	path   *familyHealth
	start  time.Time
	trial  bool
	reason string
}

type tcpDialEvidence struct {
	v4, v6      tcpObservation
	winner      string
	lastAttempt bool
}

func (e *tcpDialEvidence) observation(network string) *tcpObservation {
	if network == "tcp6" {
		return &e.v6
	}
	return &e.v4
}

// The health lock guards the shared trial, including across proxy and TUN
// schedulers. Never take scheduler.mu while holding health.mu.
func (e *tcpDialEvidence) begin(s *scheduler, a Adapter, network string) bool {
	o := e.observation(network)
	if o.path != nil {
		// A restricted DNS answer set gets a single real socket for this family.
		return !o.trial
	}
	h := s.health
	key := familyHealthKey{performanceKey(a), networkFamily(network)}
	h.mu.Lock()
	now := h.now()
	p := h.pathLocked(key, now)
	if p == nil {
		h.mu.Unlock()
		return false
	}
	o.path = p
	o.start = now
	if !p.restricted() {
		h.mu.Unlock()
		return true
	}
	if !p.trial && !p.until.After(now) {
		p.trial = true
		o.trial = true
		h.mu.Unlock()
		return true
	}
	h.mu.Unlock()
	if !e.lastAttempt && s.readyTCPAlternative(a, network) {
		*o = tcpObservation{}
		return false
	}
	// Last legal route: permit normal traffic without promoting the backoff.
	return true
}

func (s *scheduler) readyTCPAlternative(current Adapter, network string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Include the current primary while applying policy. A concurrent trial
	// must not wake a standby or consume a metered fallback.
	pool := s.candidatesLocked(nil, "")
	h := s.health
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	for _, peer := range pool {
		if peer.Name == current.Name || !adapterSupportsNetwork(peer, network) {
			continue
		}
		if h.peerReadyLocked(peer, network, now) {
			return true
		}
	}
	return false
}

func (e *tcpDialEvidence) release(h *healthTable) {
	if !e.v4.trial && !e.v6.trial {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if e.v4.trial {
		e.v4.path.trial = false
	}
	if e.v6.trial {
		e.v6.path.trial = false
	}
}

func (e *tcpDialEvidence) compare(s *scheduler, a Adapter, winner, host string, ip net.IP) {
	if winner == "" {
		return
	}
	o := e.observation(winner)
	if o.reason == "" {
		return
	}
	s.health.compareTCP(familyHealthKey{performanceKey(a), networkFamily(winner)}, *o, timeoutTargetKey(host, ip), s.performance.activity(a))
}

// Only errors proving the local interface or bound address is gone may
// affect other transports. A host/network failure can be destination-specific.
func (h *healthTable) localError(a Adapter, network string, err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	if bindingErrno(errno) {
		h.recordFamily(a, network, false)
		return true
	}
	if !interfaceDownErrno(errno) {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	k := familyHealthKey{performanceKey(a), networkFamily(network)}
	if h.families[k] == nil {
		return true
	}
	state := h.adapters[a.Name]
	if state != nil && !state.cooldownUntil.After(h.now()) {
		h.coolDownLocked(state)
		k.family = "all"
		h.changeLocked(k, "interface", TCPPathStatus{Phase: "paused", Reason: "interface_down", RetryAt: timePointer(state.cooldownUntil)}, h.now(), time.Time{})
	}
	return true
}

func (e *tcpDialEvidence) failure(s *scheduler, a Adapter, network string, err error) {
	o := e.observation(network)
	if s.health.localError(a, network, err) {
		return
	}
	if isConnectTimeout(err) {
		o.reason = "connect_timeout"
	} else if isLocalConnectFailure(err) {
		o.reason = "unreachable"
	}
}
