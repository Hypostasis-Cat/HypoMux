// Package app coordinates profile checks, device facts and publication.
// Domain computations live in routing and cannot access the profile or disk.
package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/mpcatalog"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
)

type Inventory interface {
	List() ([]adapters.View, error)
}

type Routing struct {
	settings     *config.Store
	adapters     Inventory
	publisher    *rulepublish.Publisher
	sealPassword func(routing.ProxySpec, string) (string, error)
}

func NewRouting(settings *config.Store, inventory Inventory, publisher *rulepublish.Publisher) *Routing {
	return &Routing{settings: settings, adapters: inventory, publisher: publisher}
}

func editRevision(version uint64, value any) string {
	data, _ := json.Marshal(value)
	return fmt.Sprintf("%d-%x", version, sha256.Sum256(data))
}

func routingRevision(state config.RoutingState) string {
	return editRevision(state.Manual, struct {
		Proxies []routing.ProxyServer `json:"proxies,omitempty"`
		Rules   []routing.Rule        `json:"rules,omitempty"`
		Order   []string              `json:"order,omitempty"`
	}{state.Proxies, state.Rules, state.Order})
}

func publish(ctx context.Context, store *config.Store, publisher *rulepublish.Publisher, state *config.RoutingState, source *rulepublish.Source) (bool, error) {
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !store.Revisions().SameRouting(state.Version) {
			return config.ErrRoutingChanged
		}
		return nil
	}
	return publisher.Commit(state.Rules, state.Sets, source, check, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return store.CommitRouting(state)
	}, state.Proxies...)
}

func (s *Routing) Snapshot() (routing.Snapshot, error) {
	inventory, err := s.adapters.List()
	if err != nil {
		return routing.Snapshot{}, fmt.Errorf("读取可用网卡失败：%w", err)
	}
	return s.snapshot(s.settings.Routing(), inventory), nil
}

func (s *Routing) snapshot(state config.RoutingState, inventory []adapters.View) routing.Snapshot {
	// The store returns a detached, already validated projection.
	rules := state.Rules
	if rules == nil {
		rules = []routing.Rule{}
	}
	required, reason := s.publisher.RestartRequirement(rules, state.Sets, state.Proxies...)
	return routing.Snapshot{
		Proxies: routing.ProxyViews(state.Proxies), Revision: routingRevision(state), Rules: rules, Outbounds: s.choices(inventory),
		MatchOrder: routing.MatchOrder(rules, state.Order), RestartRequired: required, RestartReason: reason,
	}
}

func (s *Routing) targets(inventory []adapters.View) map[string]string {
	return mpcatalog.Targets(filepath.Dir(s.settings.ConfigPath()), inventory)
}

func (s *Routing) choices(inventory []adapters.View) []routing.Outbound {
	out := outboundChoices(inventory)
	targets, labels := mpcatalog.Choices(filepath.Dir(s.settings.ConfigPath()), inventory)
	ids := make([]string, 0, len(targets))
	for id := range targets {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		label := labels[id]
		if label == "" {
			label = id + " · " + targets[id]
		}
		out = append(out, routing.Outbound{ID: id, Label: label, Target: targets[id]})
	}
	return out
}

func outboundChoices(adapters []adapters.View) []routing.Outbound {
	outbounds := []routing.Outbound{
		{ID: "aggregation", Label: "多网卡聚合"},
		{ID: "direct", Label: "直连 / 绕过"},
		{ID: routing.OutboundReject, Label: "拒绝连接"},
	}
	for _, adapter := range adapters {
		if !(adapter.Selected || adapter.Allowed) || !adapter.Operational {
			continue
		}
		outbounds = append(outbounds, routing.Outbound{ID: "nic_" + adapter.ID, Label: adapter.Name})
	}
	available := routing.AvailableOutbounds(adapters)
	for _, group := range []routing.Outbound{{ID: "nic_ethernet", Label: "有线网卡组"}, {ID: "nic_wifi", Label: "无线网卡组"}} {
		if _, ok := available[group.ID]; ok {
			outbounds = append(outbounds, group)
		}
	}
	return outbounds
}

func (s *Routing) Validate(rule routing.Rule, existing []routing.Rule) routing.Validation {
	inventory, err := s.adapters.List()
	if err != nil {
		return routing.Validation{Rule: rule, Message: fmt.Sprintf("读取可用网卡失败：%v", err)}
	}
	result := routing.Validate(rule, existing, inventory, s.targets(inventory))
	if result.Valid {
		state := s.settings.Routing()
		if err := routing.ValidateProxies(routing.ProxyBindings(append(slices.Clone(existing), result.Rule), state.DefaultOutbound), state.Proxies); err != nil {
			result.Valid = false
			result.Message = err.Error()
		}
	}
	return result
}

func (s *Routing) PreviewBatch(matchType string, values []string, outbound string, existing []routing.Rule) (routing.BatchPreview, error) {
	inventory, err := s.adapters.List()
	if err != nil {
		return routing.BatchPreview{}, fmt.Errorf("读取可用网卡失败：%w", err)
	}
	state := s.settings.Routing()
	return routing.PreviewBatch(inventory, matchType, values, outbound, existing, state.DefaultOutbound, state.Proxies)
}

func (s *Routing) SaveOrderedChecked(rules []routing.Rule, order []string, revision string) (routing.Snapshot, error) {
	state := s.settings.Routing()
	if revision == "" || routingRevision(state) != revision {
		return routing.Snapshot{}, config.ErrRoutingChanged
	}
	if !routing.ValidMatchOrder(order) {
		return routing.Snapshot{}, fmt.Errorf("匹配顺序必须包含进程、域名、IP，且不能重复")
	}
	state.Order = order
	return s.save(state, routing.WithMatchOrder(rules, order))
}

func (s *Routing) save(state config.RoutingState, rules []routing.Rule) (routing.Snapshot, error) {
	normalized, err := routing.NormalizeStrict(rules)
	if err != nil {
		return routing.Snapshot{}, err
	}
	inventory, err := s.adapters.List()
	if err != nil {
		return routing.Snapshot{}, fmt.Errorf("读取可用网卡失败：%w", err)
	}
	if err := routing.ValidateOutbounds(normalized, inventory, s.targets(inventory)); err != nil {
		return routing.Snapshot{}, err
	}
	if err := routing.ValidateProxies(routing.ProxyBindings(normalized, state.DefaultOutbound), state.Proxies); err != nil {
		return routing.Snapshot{}, err
	}
	state.Rules = normalized
	published, err := publish(context.Background(), s.settings, s.publisher, &state, nil)
	if err != nil {
		return routing.Snapshot{}, fmt.Errorf("保存分流规则失败：%w", err)
	}
	// Reuse the validated inventory: an enumeration failure after committing
	// would misreport the durable change as an unsuccessful save.
	result := s.snapshot(state, inventory)
	result.Published = published
	return result, nil
}

// ImportContent parses bytes already selected by the user in the UI.
func (s *Routing) ImportContent(content string) (routing.Snapshot, error) {
	backup, err := routing.ParseBackup([]byte(content))
	if err != nil {
		return routing.Snapshot{}, err
	}
	inventory, err := s.adapters.List()
	if err != nil {
		return routing.Snapshot{}, err
	}
	state := s.settings.Routing()
	if err := routing.ValidateProxies(routing.ProxyBindings(backup.Rules, state.DefaultOutbound), state.Proxies); err != nil {
		return routing.Snapshot{}, err
	}
	return routing.Snapshot{Rules: backup.Rules, Outbounds: s.choices(inventory), MatchOrder: backup.MatchOrder}, nil
}

func (s *Routing) ExportContent(rules []routing.Rule, order []string) (string, error) {
	return routing.EncodeBackup(rules, order, time.Now())
}
