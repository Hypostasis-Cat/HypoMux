package services

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/mpcatalog"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// ApprovedPlan is passed only by the Agent. Version and device checks must
// travel together all the way to the serialized operation.
type ApprovedPlan struct {
	config.Revisions
	Adapters AdapterConsent
	// A settings revision alone cannot distinguish two launches of the same
	// profile. Only external session operations populate this local pin.
	session *sessionConsent
	// The pairing file is independent of the profile revision. Keep its
	// digest in this Agent, never in an approval prompt or public status.
	remoteDigest string
	// Only a locally completed desktop TUN check can supply this field.
	// Automation instead pins the entire set of eligible exits above.
	preflight *tunStartInspection
}

type sessionConsent struct {
	id                 string
	generation         uint64
	stop               bool
	sharingRevision    uint64
	worker             string
	sharing, restoring bool
	clients            int
}

func (s *EngineService) sessionConsent(stop bool) sessionConsent {
	s.mu.Lock()
	c := sessionConsent{id: s.runtimeSession, generation: s.runtimeGeneration, stop: stop}
	h := s.hotspot
	c.restoring = stop && s.runtimeBindingRecovery != nil && s.runtimeBindingRecovery.hotspot != nil
	s.mu.Unlock()
	if stop {
		c.sharingRevision = s.hotspotLifecycle.Revision()
		if h != nil {
			state := h.snapshot()
			c.worker = state.SessionID
			c.sharing = !state.CleanupComplete
			c.clients = max(0, state.Clients)
		}
	}
	return c
}

// PinSession also describes the side effect to include in a stop prompt.
// The hotspot identifier never leaves the service.
func (p *ApprovedPlan) PinSession(s *EngineService, stop bool) (sharing bool, clients int) {
	c := s.sessionConsent(stop)
	p.session = &c
	return c.sharing || c.restoring, c.clients
}

func (p ApprovedPlan) SessionCurrent(s *EngineService) bool {
	return p.session == nil || *p.session == s.sessionConsent(p.session.stop) &&
		(!p.session.stop || !s.hotspotLifecycle.Starting())
}

func (p ApprovedPlan) SessionID() string {
	if p.session == nil {
		return ""
	}
	return p.session.id
}

func currentRemoteDigest(settings *config.Store) string {
	_, digest := mpcatalog.Snapshot(filepath.Dir(settings.ConfigPath()), nil)
	return digest
}

// PinRemotePlan is used before prompting for an external TUN start.
// Desktop starts retain the snapshot from their completed preflight.
func (p *ApprovedPlan) PinRemotePlan(settings *config.Store) error {
	current := settings.Cached()
	if !routing.Remote(current.DefaultOutbound) && !mpcatalog.Referenced(current.RoutingRules) {
		return nil
	}
	p.remoteDigest = currentRemoteDigest(settings)
	if p.remoteDigest == "" {
		return config.ErrPlanChanged
	}
	return nil
}

func (p ApprovedPlan) RemotePlanCurrent(settings *config.Store) bool {
	return p.remoteDigest == "" || p.remoteDigest == currentRemoteDigest(settings)
}

// AdapterConsent never crosses the pipe. Only pin exits the operation can use.
// Ignore enumeration order and unrelated adapters, but preserve DNS priority.
type AdapterConsent struct {
	exits []AdapterView
}

func PinAdapterConsent(inventory []AdapterView) AdapterConsent {
	var pinned AdapterConsent
	for _, a := range inventory {
		if a.Selected || a.Allowed {
			pinned.exits = append(pinned.exits, a.Clone())
		}
	}
	slices.SortFunc(pinned.exits, func(a, b AdapterView) int { return strings.Compare(a.ID, b.ID) })
	return pinned
}

func (c AdapterConsent) Matches(inventory []AdapterView) bool {
	return reflect.DeepEqual(c.exits, PinAdapterConsent(inventory).exits)
}
