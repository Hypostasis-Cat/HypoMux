package services

import (
	"context"
	"errors"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// NetworkScope captures the session that would be affected by an edit.
// It never crosses the control pipe.
type NetworkScope struct {
	generation   uint64
	Active, Busy bool
	Mode         string
	Members      []AdapterView
	bindings     []AdapterView
}

func (s *EngineService) NetworkScope() NetworkScope {
	s.mu.Lock()
	defer s.mu.Unlock()
	return NetworkScope{
		generation: s.runtimeGeneration, Active: s.runtimeBindingEnabled, Mode: s.runtimeBindingMode,
		Busy: s.closing || s.transitionPhase != "" || s.runtimeBindingRecovery != nil ||
			s.runtimeBindingRefresh || s.recovery.pending != "" || s.preflightCancel != nil,
		Members: adapters.Clone(s.runtimePool), bindings: adapters.Clone(s.runtimeBindings),
	}
}

func (n NetworkScope) Matches(next NetworkScope) bool {
	return !n.Busy && !next.Busy && n.Active == next.Active && n.generation == next.generation && n.Mode == next.Mode &&
		PinAdapterConsent(n.Members).Matches(next.Members)
}

var ErrStopBeforeEdit = errors.New("当前会话需要先停止聚合才能采用此配置")

// Resolve exclusively against the current OS inventory. A weights-only change
// must not silently replace, reorder, add or retire an active interface.
func (n NetworkScope) Resolve(current config.Profile, edit config.NetworkEdit, inventory []AdapterView) (config.Profile, []AdapterView, error) {
	next, err := edit.Apply(current)
	if err != nil {
		return config.Profile{}, nil, err
	}
	live := make(map[string]AdapterView, len(inventory))
	for _, a := range inventory {
		if a.Allowed && a.Usable() {
			live[a.ID] = a
		}
	}
	for id := range edit.Weights {
		if _, ok := live[id]; !ok {
			return config.Profile{}, nil, config.ErrInvalidNetworkEdit
		}
	}
	var pool []AdapterView
	if edit.Selected != nil {
		for _, id := range edit.Selected {
			a, ok := live[id]
			if !ok {
				return config.Profile{}, nil, config.ErrInvalidNetworkEdit
			}
			a.Selected = true
			pool = append(pool, a)
		}
		if adapters.ValidateSources(pool) != nil {
			return config.Profile{}, nil, config.ErrInvalidNetworkEdit
		}
	} else if n.Active {
		if len(n.Members) == 0 || !PinAdapterConsent(n.Members).Matches(poolMembers(inventory)) {
			return config.Profile{}, nil, config.ErrPlanChanged
		}
		pool = adapters.Clone(n.Members)
	}
	for i := range pool {
		if w, ok := edit.Weights[pool[i].ID]; ok {
			pool[i].Weight = w
		}
	}
	if n.Active && (next.Mode != n.Mode || validateLivePool(current, n.bindings, pool) != nil) {
		return next, nil, ErrStopBeforeEdit
	}
	return next, pool, nil
}

type approvedScheduling struct {
	ApprovedPlan
	change *config.NetworkEdit
	scope  NetworkScope
}

func (s *EngineService) ApplyNetwork(ctx context.Context, change config.NetworkEdit, plan ApprovedPlan, scope NetworkScope) error {
	_, err := s.saveScheduling(ctx, "", change.Strategy, nil, &approvedScheduling{ApprovedPlan: plan, change: &change, scope: scope})
	return err
}
