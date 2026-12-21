package services

import (
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
)

// bindingReview belongs to a manual Start/Stop session. It is only touched
// under EngineService.mu. A silent first observation must not take down the
// other family, explicit channels, or a shared hotspot.
type bindingReview struct {
	pending    adapters.BindingDelta
	unapplied  adapters.BindingDelta
	retryAfter time.Time
}

type bindingDecision uint8

const (
	bindingReady bindingDecision = iota
	bindingConfirm
	bindingRepeated
)

func (r *bindingReview) observe(delta adapters.BindingDelta, now time.Time) (bindingDecision, adapters.BindingDelta) {
	var held adapters.BindingDelta
	if now.Before(r.retryAfter) {
		held, delta = delta.Split(r.unapplied)
		// A continuously visible TUN-only discrepancy is not a new event
		// at the ten-minute boundary. A complete source loss still gets a
		// bounded retry even if the replacement never changes.
		if !held.Empty() && held.NeedsConfirmation() && r.unapplied.NeedsConfirmation() {
			r.retryAfter = now.Add(runtimeBindingRestartWindow)
		}
	}
	if !delta.NeedsConfirmation() {
		r.pending = adapters.BindingDelta{}
		return bindingReady, delta
	}
	confirmed, _ := delta.Split(r.pending)
	r.pending = delta
	if !confirmed.Empty() {
		return bindingReady, confirmed
	}
	if !held.Empty() {
		return bindingRepeated, held
	}
	return bindingConfirm, adapters.BindingDelta{}
}

// A completed restart can pick up a new address but leave a TUN-only DNS
// discrepancy untouched. Hold only changes that failed to take effect.
// A different address, family, DNS target or NIC remains independent.
func (r *bindingReview) restarted(attempted, outstanding adapters.BindingDelta, now time.Time) {
	*r = bindingReview{}
	stillPending, _ := outstanding.Split(attempted)
	if !stillPending.Empty() {
		r.unapplied = stillPending
		r.retryAfter = now.Add(runtimeBindingRestartWindow)
	}
}

// Recovery must outlive a failed automatic startup. Retry the first failure
// on the next scan, then back off, keeping manual Start and Stop responsive.
func (r *runtimeBindingRecovery) failedAt(now time.Time) {
	r.failures++
	if r.failures < 2 {
		return
	}
	delay := min(2*runtimeBindingPollInterval<<min(r.failures-2, 3), time.Minute)
	r.retryAt = now.Add(delay)
}

// During automatic cleanup and retry the user still owns a cancellable
// operation. Never advertise a second Start while a retry is scheduled.
// Recovery of partially released resources takes priority.
func (s *EngineService) transitionLocked() (phase, binding string) {
	r := s.runtimeBindingRecovery
	if r == nil || !s.runtimeBindingEnabled || s.closing || s.recovery.pending != "" {
		return s.transitionPhase, ""
	}
	if r.waiting {
		return "starting", "waiting"
	}
	if r.failures > 0 && s.transitionPhase == "" {
		return "starting", "retry"
	}
	return "starting", r.cause
}

func bindingCause(changes []adapters.BindingChange) string {
	cause := "adapter"
	for _, change := range changes {
		switch change.Field {
		case "ipv4", "ipv6":
			return change.Field
		case "selection":
			cause = "selection"
		case "dns_ipv4", "dns_ipv6":
			if cause == "adapter" {
				cause = "dns"
			}
		}
	}
	return cause
}
