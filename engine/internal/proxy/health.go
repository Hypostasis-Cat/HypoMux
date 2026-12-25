package proxy

import (
	"context"
	"errors"
	"net"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/expiry"
)

const (
	domainFailureThreshold = 2
	domainEvidenceTTL      = 10 * time.Minute
	domainQuarantineTTL    = 30 * time.Minute
)

// Consecutive connect timeouts that another adapter overcame for the same flow
// before the link itself is cooled down. The timeouts must also span distinct
// destinations: one network that only this link cannot reach (a blocked CDN
// range, an intranet behind another NIC) is not evidence that the link is dead.
const (
	adapterTimeoutFailureThreshold = 3
	adapterTimeoutTargetThreshold  = 2
)

var adapterFailureBackoff = [...]time.Duration{
	2 * time.Second,
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
}

type adapterHealth struct {
	consecutiveFailures int
	timeoutFailures     int
	firstTimeoutAt      time.Time
	timeoutTargets      map[string]struct{}
	successes           uint64
	failures            uint64
	lastSuccessAt       time.Time
	lastFailureAt       time.Time
	cooldownUntil       time.Time
	domains             map[string]*domainHealth
	domainExpiry        expiry.Index[string]
}

type domainHealth struct {
	evidence  int
	expiresAt time.Time
}

type healthTable struct {
	mu                    sync.Mutex
	adapters              map[string]*adapterHealth
	families              map[familyHealthKey]FamilyHealthSnapshot
	now                   func() time.Time
	domainIsolation       bool
	domainIsolationExpiry bool
}

// DomainQuarantineKey identifies one adapter's quarantine of one domain.
type DomainQuarantineKey struct {
	Adapter string `json:"adapter"`
	Domain  string `json:"domain"`
}

// DomainQuarantineUpdate changes quarantine state on a running engine. A nil
// Expiry keeps the current automatic-expiry policy.
type DomainQuarantineUpdate struct {
	Expiry *bool                 `json:"expiry,omitempty"`
	Clear  bool                  `json:"clear,omitempty"`
	Remove []DomainQuarantineKey `json:"remove,omitempty"`
}

// DomainQuarantineUpdateResult reports whether an engine run received the
// update. Applied is false when no engine has been started.
type DomainQuarantineUpdateResult struct {
	Applied bool `json:"applied"`
}

type adapterHealthSnapshot struct {
	State               string
	ConsecutiveFailures int
	Successes           uint64
	Failures            uint64
	LastSuccessAt       time.Time
	LastFailureAt       time.Time
	CooldownUntil       time.Time
	DomainQuarantines   int
}

type domainQuarantineSnapshot struct {
	Adapter   string
	Domain    string
	Evidence  int
	ExpiresAt time.Time
}

func newHealthTable(adapters []Adapter) *healthTable {
	return newHealthTableConfigured(adapters, true, true, nil)
}

func newHealthTableConfigured(
	adapters []Adapter,
	domainIsolation bool,
	domainIsolationExpiry bool,
	seeds []DomainQuarantineSeed,
) *healthTable {
	table := &healthTable{
		adapters:              make(map[string]*adapterHealth, len(adapters)),
		now:                   time.Now,
		domainIsolation:       domainIsolation,
		domainIsolationExpiry: domainIsolationExpiry,
	}
	for _, adapter := range adapters {
		table.adapters[adapter.Name] = &adapterHealth{
			domains: make(map[string]*domainHealth),
		}
	}
	for _, seed := range seeds {
		state := table.adapters[seed.Adapter]
		if state == nil {
			continue
		}
		domain := normalizeDomain(seed.Domain)
		state.domains[domain] = &domainHealth{
			evidence: domainFailureThreshold, expiresAt: seed.ExpiresAt.UTC(),
		}
		if !seed.ExpiresAt.IsZero() {
			state.domainExpiry.Set(domain, seed.ExpiresAt.UTC())
		} else {
			state.domainExpiry.Delete(domain)
		}
	}
	return table
}

func (h *healthTable) candidates(
	dst []Adapter,
	adapters []Adapter,
	excluded map[string]struct{},
	domain string,
) []Adapter {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.now()
	if h.domainIsolation {
		domain = normalizeDomain(domain)
	} else {
		domain = ""
	}
	// Keep only the best available tier. Within a live tier preserve pool
	// order. If all links are cooling, return just the earliest recovery,
	// preferring one that is not quarantined for this domain.
	const (
		healthy = iota
		quarantined
		cooling
		coolingQuarantined
		none
	)
	best := none
	var earliest time.Time
	dst = dst[:0]
	for _, adapter := range adapters {
		if _, skip := excluded[adapter.Name]; skip {
			continue
		}
		state := h.adapters[adapter.Name]
		if state == nil {
			continue
		}
		h.pruneExpiredDomains(state, now)
		tier := healthy
		blocked := h.domainQuarantined(state, domain, now)
		if state.cooldownUntil.After(now) {
			tier = cooling
			if blocked {
				tier = coolingQuarantined
			}
		} else if blocked {
			tier = quarantined
		}
		if tier > best {
			continue
		}
		if tier >= cooling {
			if tier == best && !state.cooldownUntil.Before(earliest) {
				continue
			}
			earliest = state.cooldownUntil
		}
		if tier < best || tier >= cooling {
			dst = dst[:0]
			best = tier
		}
		dst = append(dst, adapter)
	}
	return dst
}

func (h *healthTable) recordLocalFailure(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.adapters[name]
	if state == nil {
		return
	}
	h.coolDownLocked(state)
}

// recordComparativeTimeout counts a connect timeout on name that another
// adapter overcame for the same flow. A link that keeps its address but stops
// forwarding (Wi-Fi out of range, an expired captive portal) yields no local
// errno, so without this it stays "healthy" and every new flow pays a full
// connect budget on it before falling back. Timeouts seen on every adapter,
// such as an unreachable destination, never reach this method. target is the
// destination key from timeoutTargetKey.
func (h *healthTable) recordComparativeTimeout(name string, target string) {
	h.recordTimeoutSince(name, target, time.Time{}, tcpIdle)
}
func (h *healthTable) recordTimeoutSince(name, target string, started time.Time, activity tcpActivity) {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.adapters[name]
	if state == nil {
		return
	}
	if !started.IsZero() && state.lastSuccessAt.After(started) {
		return
	}
	if state.timeoutFailures == 0 {
		state.firstTimeoutAt = h.now()
	}
	state.timeoutFailures++
	// Only the count up to the threshold matters, so the set stays bounded.
	if len(state.timeoutTargets) < adapterTimeoutTargetThreshold {
		if state.timeoutTargets == nil {
			state.timeoutTargets = make(map[string]struct{}, adapterTimeoutTargetThreshold)
		}
		state.timeoutTargets[target] = struct{}{}
	}
	// Incoming payload can outlive the ability to dial. A sustained upload
	// is weaker evidence: allow one extra failure only during a short burst.
	threshold := adapterTimeoutFailureThreshold
	if state.consecutiveFailures == 0 {
		switch activity {
		case tcpReceiving:
			threshold += 2
		case tcpUploading:
			if age := h.now().Sub(state.firstTimeoutAt); age >= 0 && age <= 2*time.Second {
				threshold++
			}
		}
	}
	if state.timeoutFailures < threshold ||
		len(state.timeoutTargets) < adapterTimeoutTargetThreshold {
		return
	}
	// Keep the counter: a half-open probe that times out again escalates the
	// backoff immediately, while any success resets it.
	h.coolDownLocked(state)
}

func (h *healthTable) coolDownLocked(state *adapterHealth) {
	now := h.now().UTC()
	state.failures++
	state.consecutiveFailures++
	state.lastFailureAt = now
	index := state.consecutiveFailures - 1
	if index >= len(adapterFailureBackoff) {
		index = len(adapterFailureBackoff) - 1
	}
	state.cooldownUntil = now.Add(adapterFailureBackoff[index])
}

func (h *healthTable) recordSuccess(name string, domain string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.adapters[name]
	if state == nil {
		return
	}
	now := h.now().UTC()
	state.successes++
	state.consecutiveFailures = 0
	state.timeoutFailures = 0
	state.firstTimeoutAt = time.Time{}
	state.timeoutTargets = nil
	state.cooldownUntil = time.Time{}
	state.lastSuccessAt = now
	domain = normalizeDomain(domain)
	// With automatic expiry disabled, a confirmed quarantine lasts until the
	// user removes it. candidates still falls back to a quarantined adapter when
	// nothing else is available, so such a success must not end the quarantine.
	if entry := state.domains[domain]; entry != nil && !h.domainIsolationExpiry &&
		entry.evidence >= domainFailureThreshold {
		return
	}
	delete(state.domains, domain)
	state.domainExpiry.Delete(domain)
}

// updateDomainQuarantines applies a live change from the desktop. Expiry is
// applied first so the removals below always act on the final state.
func (h *healthTable) updateDomainQuarantines(update DomainQuarantineUpdate) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now().UTC()
	if update.Expiry != nil && *update.Expiry != h.domainIsolationExpiry {
		h.domainIsolationExpiry = *update.Expiry
		for _, state := range h.adapters {
			h.pruneExpiredDomains(state, now)
			for domain, entry := range state.domains {
				if entry.evidence < domainFailureThreshold {
					continue
				}
				if !h.domainIsolationExpiry {
					entry.expiresAt = now.AddDate(100, 0, 0)
				} else if deadline := now.Add(domainQuarantineTTL); entry.expiresAt.After(deadline) {
					entry.expiresAt = deadline
				}
				state.domainExpiry.Set(domain, entry.expiresAt)
			}
		}
	}
	if update.Clear {
		for _, state := range h.adapters {
			for domain := range state.domains {
				state.domainExpiry.Delete(domain)
			}
			state.domains = make(map[string]*domainHealth)
		}
	}
	for _, key := range update.Remove {
		state := h.adapters[key.Adapter]
		if state == nil {
			continue
		}
		domain := normalizeDomain(key.Domain)
		delete(state.domains, domain)
		state.domainExpiry.Delete(domain)
	}
}

func (h *healthTable) domainExpiryEnabled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.domainIsolationExpiry
}

func (h *healthTable) recordComparativeDomainFailure(
	name string,
	domain string,
) {
	if !h.domainIsolation {
		return
	}
	domain = normalizeDomain(domain)
	if domain == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	state := h.adapters[name]
	if state == nil {
		return
	}
	now := h.now().UTC()
	h.pruneExpiredDomains(state, now)
	entry := state.domains[domain]
	if entry == nil || (!entry.expiresAt.IsZero() && !entry.expiresAt.After(now)) {
		entry = &domainHealth{}
		state.domains[domain] = entry
	}
	entry.evidence++
	if entry.evidence >= domainFailureThreshold {
		if h.domainIsolationExpiry {
			entry.expiresAt = now.Add(domainQuarantineTTL)
		} else {
			entry.expiresAt = now.AddDate(100, 0, 0)
		}
	} else {
		entry.expiresAt = now.Add(domainEvidenceTTL)
	}
	state.domainExpiry.Set(domain, entry.expiresAt)
}

func (h *healthTable) snapshot() (
	map[string]adapterHealthSnapshot,
	[]domainQuarantineSnapshot,
) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now().UTC()
	adapters := make(map[string]adapterHealthSnapshot, len(h.adapters))
	var quarantines []domainQuarantineSnapshot
	for name, state := range h.adapters {
		h.pruneExpiredDomains(state, now)
		domainCount := 0
		for domain, entry := range state.domains {
			if !h.domainIsolation {
				break
			}
			if entry.evidence < domainFailureThreshold ||
				!entry.expiresAt.After(now) {
				continue
			}
			domainCount++
			quarantines = append(quarantines, domainQuarantineSnapshot{
				Adapter:   name,
				Domain:    domain,
				Evidence:  entry.evidence,
				ExpiresAt: entry.expiresAt,
			})
		}
		stateName := "healthy"
		if state.cooldownUntil.After(now) {
			stateName = "cooldown"
		} else if state.consecutiveFailures > 0 {
			stateName = "probing"
		}
		adapters[name] = adapterHealthSnapshot{
			State:               stateName,
			ConsecutiveFailures: state.consecutiveFailures,
			Successes:           state.successes,
			Failures:            state.failures,
			LastSuccessAt:       state.lastSuccessAt,
			LastFailureAt:       state.lastFailureAt,
			CooldownUntil:       state.cooldownUntil,
			DomainQuarantines:   domainCount,
		}
	}
	sort.Slice(quarantines, func(i int, j int) bool {
		if quarantines[i].Adapter == quarantines[j].Adapter {
			return quarantines[i].Domain < quarantines[j].Domain
		}
		return quarantines[i].Adapter < quarantines[j].Adapter
	})
	return adapters, quarantines
}

func (h *healthTable) domainQuarantined(
	state *adapterHealth,
	domain string,
	now time.Time,
) bool {
	if domain == "" {
		return false
	}
	entry := state.domains[domain]
	return entry != nil &&
		entry.evidence >= domainFailureThreshold &&
		entry.expiresAt.After(now)
}

func (h *healthTable) pruneExpiredDomains(
	state *adapterHealth,
	now time.Time,
) {
	for {
		domain, ok := state.domainExpiry.PopExpired(now)
		if !ok {
			return
		}
		delete(state.domains, domain)
	}
}

func normalizeDomain(domain string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
}

// timeoutTargetKey groups destinations for timeout evidence. Literal IPs are
// folded to their /24 or /48 so that the addresses of one blocked service do
// not count as separate destinations; domain targets use the domain itself.
func timeoutTargetKey(host string, ip net.IP) string {
	if ip4 := ip.To4(); ip4 != nil {
		return ip4.Mask(net.CIDRMask(24, 32)).String() + "/24"
	}
	if ip != nil {
		return ip.Mask(net.CIDRMask(48, 128)).String() + "/48"
	}
	return normalizeDomain(host)
}

func isConnectTimeout(err error) bool {
	var networkError net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkError) && networkError.Timeout())
}

func isLocalConnectFailure(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	return isLocalConnectErrno(errno)
}
