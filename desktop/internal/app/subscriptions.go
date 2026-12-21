package app

import (
	"context"
	"errors"
	"fmt"
	"os"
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
	Revision string            `json:"revision"`
	Sets     []routing.RuleSet `json:"sets"`
}

func subscriptions(sets []routing.RuleSet, revision uint64) RuleSetSnapshot {
	// Status, timestamps and cache metadata are not editable fields.
	editable := make([]routing.RuleSet, len(sets))
	for i, set := range sets {
		editable[i] = routing.RuleSet{ID: set.ID, Name: set.Name, URL: set.URL, Disabled: set.Disabled, Priority: set.Priority, Outbound: set.Outbound}
	}
	if sets == nil {
		sets = []routing.RuleSet{}
	}
	return RuleSetSnapshot{Revision: editRevision(revision, editable), Sets: sets}
}

func (s *RuleSets) Snapshot() RuleSetSnapshot {
	state := s.settings.Subscriptions()
	return subscriptions(state.Sets, state.Revision)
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
			for _, value := range rule[kind] {
				if query != "" && !strings.Contains(strings.ToLower(value), query) {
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
	normalized, err := s.normalize(sets)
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
		normalized[i] = status
	}

	state.Sets = normalized
	if _, err := publish(context.Background(), s.settings, s.publisher, &state, nil); err != nil {
		return RuleSetSnapshot{}, fmt.Errorf("保存外部规则集失败：%w", err)
	}
	return subscriptions(state.Sets, state.Subscriptions), nil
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
	if _, err := s.publisher.ReadSource(set); err != nil {
		set.ETag, set.LastModified = "", ""
	}
	fetched, err := s.fetch(ctx, set)
	if ctx.Err() != nil {
		return ctx.Err()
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
	if !fetched.NotModified {
		current.PendingDownload = false
		current.ContentSHA256 = routing.Digest(payload)
		current.ETag = fetched.ETag
		current.LastModified = fetched.LastModified
		current.Format = parsed.Format
		current.EntryCount = count
		current.IgnoredCount = parsed.Ignored
	}
	current.UpdatedAt = s.now().Unix()
	current.LastError = ""
	source := &rulepublish.Source{Set: *current, Data: payload, NotModified: fetched.NotModified}
	_, err = publish(ctx, s.settings, s.publisher, &state, source)
	return err
}

func (s *RuleSets) ingestionFailed(id string, epoch uint64, failure error) error {
	state, index, err := s.settings.RefreshState(id, epoch)
	if err != nil {
		return errors.Join(failure, err)
	}
	state.Sets[index].UpdatedAt = s.now().Unix()
	state.Sets[index].LastError = failure.Error()
	if err := s.settings.CommitRouting(&state); err != nil {
		return errors.Join(failure, fmt.Errorf("写入订阅错误状态失败：%w", err))
	}
	return failure
}

func (s *RuleSets) normalize(sets []routing.RuleSet) ([]routing.RuleSet, error) {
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
	if err := routing.ValidateRuleSetOutbounds(normalized, adapters); err != nil {
		return nil, err
	}
	return normalized, nil
}
