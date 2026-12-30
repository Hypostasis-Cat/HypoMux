package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/subscription"
)

// RuleSets owns the bounded subscription job. A slow download does not hold
// the publisher or profile writer and cannot undo newer edits.
type RuleSets struct {
	settings  *config.Store
	adapters  Inventory
	publisher *rulepublish.Publisher
	fetch     func(context.Context, routing.RuleSet) (subscription.Result, error)
	now       func() time.Time
	mu        sync.Mutex
	cancel    context.CancelFunc
	paused    bool
}

func NewRuleSets(settings *config.Store, adapters Inventory, publisher *rulepublish.Publisher) *RuleSets {
	return &RuleSets{settings: settings, adapters: adapters, publisher: publisher, fetch: subscription.Fetch, now: time.Now}
}

type RuleSetSnapshot struct {
	Revision        string            `json:"revision"`
	Sets            []routing.RuleSet `json:"sets"`
	CacheIssues     map[string]string `json:"cache_issues,omitempty"`
	PendingRestart  []string          `json:"pending_restart,omitempty"`
	PinnedOutbounds map[string]string `json:"pinned_outbounds,omitempty"`
}

func subscriptions(sets []routing.RuleSet, revision uint64) RuleSetSnapshot {
	// Status, timestamps and cache metadata are not editable fields.
	editable := make([]routing.RuleSet, len(sets))
	for i, set := range sets {
		editable[i] = set.Editable()
	}
	if sets == nil {
		sets = []routing.RuleSet{}
	}
	return RuleSetSnapshot{Revision: editRevision(revision, editable), Sets: sets}
}

func (s *RuleSets) Snapshot() RuleSetSnapshot {
	state := s.settings.Subscriptions()
	return s.snapshot(state.Sets, state.Revision)
}

func (s *RuleSets) snapshot(sets []routing.RuleSet, rev uint64) RuleSetSnapshot {
	snap := subscriptions(sets, rev)
	snap.CacheIssues, snap.PendingRestart, snap.PinnedOutbounds = s.publisher.Inspect(sets)
	return snap
}

type RuleSetEntry struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type RuleSetEntries struct {
	Entries    []RuleSetEntry `json:"entries"`
	Total      int            `json:"total"`
	Downloaded bool           `json:"downloaded"`
}

// Entries reads the last downloaded source, including disabled subscriptions.
// Only configured IDs are accepted; callers cannot supply a filesystem path.
// Filtering and pagination bound the response sent to the desktop UI.
func (s *RuleSets) Entries(id, query string, offset, limit int) (RuleSetEntries, error) {
	result := RuleSetEntries{Entries: []RuleSetEntry{}}
	selected, _, found := s.settings.Subscriptions().Lookup(id)
	if !found {
		return result, errors.New("外部规则集不存在或已被删除")
	}
	rules, err := s.publisher.ReadSource(selected)
	if errors.Is(err, os.ErrNotExist) {
		return result, nil
	}
	if err != nil {
		return result, fmt.Errorf("读取规则集内容失败：%w", err)
	}
	result.Downloaded = true
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	query = strings.ToLower(strings.TrimSpace(query))
	kinds := routing.EntryKinds()
	for _, rule := range rules {
		for _, kind := range kinds {
			values := rule[kind]
			if query == "" {
				start := min(len(values), max(0, offset-result.Total))
				end := min(len(values), start+limit-len(result.Entries))
				for _, v := range values[start:end] {
					result.Entries = append(result.Entries, RuleSetEntry{Kind: kind, Value: v})
				}
				result.Total += len(values)
				continue
			}
			for _, value := range values {
				if !strings.Contains(strings.ToLower(value), query) {
					continue
				}
				if result.Total >= offset && len(result.Entries) < limit {
					result.Entries = append(result.Entries, RuleSetEntry{Kind: kind, Value: value})
				}
				result.Total++
			}
		}
	}
	return result, nil
}

func (s *RuleSets) SaveChecked(sets []routing.RuleSet, revision string) (RuleSetSnapshot, error) {
	state := s.settings.Routing()
	if revision == "" || subscriptions(state.Sets, state.Subscriptions).Revision != revision {
		return RuleSetSnapshot{}, config.ErrRoutingChanged
	}
	normalized, err := s.normalize(sets, state.Sets)
	if err != nil {
		return RuleSetSnapshot{}, err
	}
	// Ingestion status belongs to the service, not a possibly stale UI snapshot.
	for i, requested := range normalized {
		status := routing.RuleSet{PendingDownload: true}
		for _, existing := range state.Sets {
			if existing.ID == requested.ID && existing.URL == requested.URL {
				status = existing
				break
			}
		}
		status.ID, status.Name, status.URL = requested.ID, requested.Name, requested.URL
		status.Outbound, status.Priority, status.Disabled = requested.Outbound, requested.Priority, requested.Disabled
		status.IntervalHours, status.ManualFirst = requested.IntervalHours, requested.ManualFirst
		normalized[i] = status
	}

	state.Sets = normalized
	if _, err := publish(context.Background(), s.settings, s.publisher, &state, nil); err != nil {
		return RuleSetSnapshot{}, fmt.Errorf("保存外部规则集失败：%w", err)
	}
	return s.snapshot(state.Sets, state.Subscriptions), nil
}

func (s *RuleSets) Pause() {
	s.mu.Lock()
	s.paused = true
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *RuleSets) Resume() {
	s.mu.Lock()
	s.paused = false
	s.mu.Unlock()
}

func (s *RuleSets) Refresh(ctx context.Context, id, revision string) (RuleSetSnapshot, error) {
	if err := s.refresh(ctx, id, revision); err != nil {
		return RuleSetSnapshot{}, err
	}
	return s.Snapshot(), nil
}

func (s *RuleSets) refresh(parent context.Context, id, revision string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("缺少规则集标识")
	}
	s.mu.Lock()
	if s.cancel != nil || s.paused {
		s.mu.Unlock()
		return errors.New("订阅更新正在进行或后台正在退出")
	}
	ctx, cancel := context.WithTimeout(parent, subscription.Timeout+10*time.Second)
	s.cancel = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.cancel = nil
		s.mu.Unlock()
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	observed := s.settings.Subscriptions()
	set, epoch, ok := observed.Lookup(id)
	if !ok {
		return errors.New("外部规则集不存在或已被删除")
	}
	if revision == "" || subscriptions(observed.Sets, observed.Revision).Revision != revision {
		return config.ErrRoutingChanged
	}
	// Never use a validator when the corresponding local payload was lost.
	cacheErr := s.publisher.CheckSource(set)
	// A legacy Clash cache may contain fields from outside payload. Reparse
	// the upstream document once even when its validator hasn't changed.
	if cacheErr != nil || (set.Format == routing.RuleSetFormatClashProvider && set.LastSuccessAt == 0) {
		set.ETag, set.LastModified = "", ""
	}
	fetched, err := s.fetch(ctx, set)
	if parent.Err() != nil {
		return parent.Err()
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = ctx.Err()
	}
	if err != nil {
		return s.ingestionFailed(id, epoch, fmt.Errorf("更新外部规则集 %s 失败：%w", set.Name, err))
	}
	if fetched.NotModified && set.ETag == "" && set.LastModified == "" {
		return s.ingestionFailed(id, epoch, errors.New("订阅服务器返回未修改，但没有可用的本地缓存"))
	}
	var parsed routing.Subscription
	var payload []byte
	var count int
	if !fetched.NotModified {
		parsed, err = routing.ParseSubscription(fetched.Body)
		if err != nil {
			return s.ingestionFailed(id, epoch, fmt.Errorf("解析外部规则集 %s 失败：%w", set.Name, err))
		}
		payload, count, err = routing.EncodeSource(parsed.Rules)
		if err != nil {
			return s.ingestionFailed(id, epoch, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	state, index, err := s.settings.RefreshState(id, epoch)
	if err != nil {
		return err
	}
	current := &state.Sets[index]
	now := s.now().Unix()
	if !fetched.NotModified {
		digest := routing.Digest(payload)
		if digest != current.ContentSHA256 || current.UpdatedAt == 0 {
			current.UpdatedAt = now
		}
		current.PendingDownload = false
		current.ContentSHA256 = digest
		current.ETag = fetched.ETag
		current.LastModified = fetched.LastModified
		current.Format = parsed.Format
		current.EntryCount = count
		current.IgnoredCount = parsed.Ignored
	}
	current.CheckedAt, current.LastSuccessAt = now, now
	current.LastError = ""
	source := &rulepublish.Source{Set: *current, Data: payload, NotModified: fetched.NotModified,
		Repair: cacheErr != nil && !set.PendingDownload && (set.ContentSHA256 != "" || set.EntryCount > 0)}
	_, err = publish(ctx, s.settings, s.publisher, &state, source)
	return err
}

func (s *RuleSets) ingestionFailed(id string, epoch uint64, failure error) error {
	state, index, err := s.settings.RefreshState(id, epoch)
	if err != nil {
		return errors.Join(failure, err)
	}
	state.Sets[index].CheckedAt = s.now().Unix()
	state.Sets[index].LastError = failure.Error()
	if err := s.settings.CommitRouting(&state); err != nil {
		return errors.Join(failure, fmt.Errorf("写入订阅错误状态失败：%w", err))
	}
	return failure
}

func (s *RuleSets) normalize(sets, previous []routing.RuleSet) ([]routing.RuleSet, error) {
	normalized := make([]routing.RuleSet, 0, len(sets))
	for _, set := range sets {
		set.ID = strings.TrimSpace(set.ID)
		if set.ID == "" {
			set.ID = newRuleSetID()
		}
		set.Name = strings.TrimSpace(set.Name)
		set.URL = strings.TrimSpace(set.URL)
		set.Outbound = strings.TrimSpace(set.Outbound)
		normalized = append(normalized, set)
	}
	if err := routing.ValidateRuleSets(normalized); err != nil {
		return nil, err
	}
	adapters, err := s.adapters.List()
	if err != nil {
		return nil, fmt.Errorf("读取可用网卡失败：%w", err)
	}
	// TUN startup validates every active binding. During editing allow an
	// unchanged offline binding so it cannot prevent retiring its siblings.
	for _, next := range normalized {
		if next.Disabled || slices.ContainsFunc(previous, func(old routing.RuleSet) bool {
			return old.ID == next.ID && !old.Disabled && old.Outbound == next.Outbound
		}) {
			continue
		}
		if err := routing.ValidateRuleSetOutbounds([]routing.RuleSet{next}, adapters); err != nil {
			return nil, fmt.Errorf("%s：%w", next.Name, err)
		}
	}
	return normalized, nil
}

// RefreshDue uses the same cancellation, epoch and commit guards as a manual
// update. Re-read each row after waiting for a previous network operation.
func (s *RuleSets) RefreshDue(ctx context.Context) {
	for _, item := range s.settings.Subscriptions().Sets {
		if ctx.Err() != nil {
			return
		}
		if item.Disabled || item.IntervalHours <= 0 {
			continue
		}
		state := s.settings.Subscriptions()
		set, _, ok := state.Lookup(item.ID)
		if !ok || set.Disabled || set.IntervalHours <= 0 {
			continue
		}
		last := max(set.CheckedAt, set.UpdatedAt)
		if last > 0 && s.now().Unix()-last < int64(set.IntervalHours)*3600 {
			continue
		}
		// A fetch/parse failure records its own check time. A concurrent
		// edit or busy publisher is retried on a later tick.
		_ = s.refresh(ctx, set.ID, subscriptions(state.Sets, state.Revision).Revision)
	}
}

func (s *RuleSets) Lookup(target, revision string) (routing.Lookup, error) {
	state := s.settings.Routing()
	if revision == "" || subscriptions(state.Sets, state.Subscriptions).Revision != revision {
		return routing.Lookup{}, config.ErrRoutingChanged
	}
	profile, version := s.settings.Read()
	if !state.Version.SameRouting(version) {
		return routing.Lookup{}, config.ErrRoutingChanged
	}
	fallback, err := config.NormalizeDefaultOutbound(profile.DefaultOutbound)
	if err != nil {
		return routing.Lookup{}, err
	}
	rules := state.Rules
	if routing.ValidMatchOrder(state.Order) {
		rules = routing.WithMatchOrder(rules, state.Order)
	}
	result, err := s.publisher.Lookup(target, rules, state.Sets, fallback)
	if !state.Version.SameRouting(s.settings.Revisions()) {
		return routing.Lookup{}, config.ErrRoutingChanged
	}
	return result, err
}
