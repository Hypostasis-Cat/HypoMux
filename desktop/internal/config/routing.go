package config

import (
	"errors"
	"slices"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

var ErrRoutingChanged = errors.New("分流规则或可用出口已更改，请重新载入并核对后保存")

// RoutingState is a detached projection. Its revision covers the rules,
// subscriptions, and egress permissions used during validation.
type RoutingState struct {
	DefaultOutbound       string
	Proxies               []routing.ProxyServer
	Rules                 []routing.Rule
	Order                 []string
	Sets                  []routing.RuleSet
	Version               Revisions
	Manual, Subscriptions uint64
}

func (s *Store) Routing() RoutingState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.routingLocked()
}

// ProxyNames keeps connection polling independent of rule count and secrets.
// A rename does not require rebuilding the running proxy session.
func (s *Store) ProxyNames() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	names := make(map[string]string, len(s.settings.ProxyServers))
	for _, p := range s.settings.ProxyServers {
		names[p.ID] = p.Name
	}
	return names
}

func (s *Store) routingLocked() RoutingState {
	return RoutingState{
		DefaultOutbound: s.settings.DefaultOutbound,
		Proxies:         slices.Clone(s.settings.ProxyServers),
		Rules:           slices.Clone(s.settings.RoutingRules),
		Order:           slices.Clone(s.settings.RoutingMatchOrder),
		Sets:            cloneRuleSets(s.settings.RuleSets),
		Version:         s.revisions, Manual: s.manualRevision, Subscriptions: s.subscriptionRevision,
	}
}

func (r Revisions) SameRouting(expected Revisions) bool {
	return r.Routing == expected.Routing && r.Scheduling == expected.Scheduling
}

// CommitRouting joins the publication transaction at its final step. A
// changed read set fails the transaction so the publisher restores every file.
// Unrelated preferences are merged from the latest successful commit.
// On success return the exact edit versions to the submitting use case,
// without a second read that could accidentally acknowledge a later save.
func (s *Store) CommitRouting(state *RoutingState) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	if !s.revisions.SameRouting(state.Version) {
		return ErrRoutingChanged
	}
	if len(state.Order) > 0 && !routing.ValidMatchOrder(state.Order) {
		return errors.New("无效的分流匹配顺序")
	}
	if !slices.Equal(state.Rules, s.settings.RoutingRules) {
		normalized, err := routing.NormalizeStrict(state.Rules)
		if err != nil {
			return err
		}
		if !slices.Equal(normalized, state.Rules) {
			return errors.New("分流规则需要先规范化并去重")
		}
	}
	if err := routing.ValidateProxies(routing.ProxyBindings(state.Rules, s.settings.DefaultOutbound), state.Proxies); err != nil {
		return err
	}
	if err := routing.ValidateRuleSets(state.Sets); err != nil {
		return err
	}
	next := s.settings
	next.ProxyServers = state.Proxies
	next.RoutingRules = state.Rules
	next.RoutingMatchOrder = state.Order
	next.RuleSets = state.Sets
	if err := s.commitLocked(next); err != nil {
		return err
	}
	state.Version = s.revisions
	state.Manual, state.Subscriptions = s.manualRevision, s.subscriptionRevision
	return nil
}

// Source generations are Agent-local because downloads cannot survive a
// restart. A -> B -> A and delete/re-add invalidate an old response. A
// concurrent priority, label or enablement edit can still be merged.
func (s *Store) advanceEdits(nextProfile Profile, version uint64) {
	if !slices.Equal(nextProfile.ProxyServers, s.settings.ProxyServers) || !slices.Equal(nextProfile.RoutingRules, s.settings.RoutingRules) || !slices.Equal(nextProfile.RoutingMatchOrder, s.settings.RoutingMatchOrder) {
		s.manualRevision = version
	}
	next := nextProfile.RuleSets
	if !slices.EqualFunc(next, s.settings.RuleSets, func(a, b routing.RuleSet) bool {
		return a.Editable() == b.Editable()
	}) {
		s.subscriptionRevision = version
	}
	old := make(map[string]string, len(s.settings.RuleSets))
	for _, set := range s.settings.RuleSets {
		old[set.ID] = set.URL
	}
	epochs := make(map[string]uint64, len(next))
	for _, set := range next {
		if url, ok := old[set.ID]; ok && url == set.URL {
			epochs[set.ID] = s.sourceEpochs[set.ID]
		} else {
			epochs[set.ID] = version
		}
	}
	s.sourceEpochs = epochs
}

// SubscriptionState is independent of the size of the manual routing table.
// The source epoch map is immutable after publication and private to config.
type SubscriptionState struct {
	Sets     []routing.RuleSet
	Revision uint64
	epochs   map[string]uint64
}

func (s *Store) Subscriptions() SubscriptionState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return SubscriptionState{Sets: cloneRuleSets(s.settings.RuleSets), Revision: s.subscriptionRevision, epochs: s.sourceEpochs}
}

func (current SubscriptionState) Lookup(id string) (routing.RuleSet, uint64, bool) {
	for _, item := range current.Sets {
		if item.ID == id {
			return item, current.epochs[id], true
		}
	}
	return routing.RuleSet{}, 0, false
}

// RefreshState returns the latest edits and the checked source identity
// from one lock acquisition. A deleted subscription cannot be resurrected.
func (s *Store) RefreshState(id string, epoch uint64) (RoutingState, int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.sourceEpochs[id] == epoch {
		for i, set := range s.settings.RuleSets {
			if set.ID == id {
				return s.routingLocked(), i, nil
			}
		}
	}
	return RoutingState{}, -1, errors.New("规则集已删除或订阅地址已更改，请重新更新")
}

func (s *Store) SetSteamCDNEnabled(enabled bool) (Profile, error) {
	s.writer.Lock()
	defer s.writer.Unlock()
	next := s.settings
	next.SteamCDNEnabled = enabled
	if err := s.commitLocked(next); err != nil {
		return Profile{}, err
	}
	return Clone(s.settings), nil
}
