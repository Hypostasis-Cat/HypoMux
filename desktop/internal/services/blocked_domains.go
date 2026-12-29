package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/jsonobject"
)

type BlockedDomainEntry struct {
	Adapter          string    `json:"adapter"`
	Domain           string    `json:"domain"`
	ExpiresAt        time.Time `json:"expires_at"`
	RemainingSeconds int64     `json:"remaining_seconds"`
	Permanent        bool      `json:"permanent"`
}

type BlockedDomainSnapshot struct {
	Enabled   bool                 `json:"enabled"`
	UseExpiry bool                 `json:"use_expiry"`
	Entries   []BlockedDomainEntry `json:"entries"`
}

const (
	// blockedDomainExpiryTTL matches the engine's quarantine lifetime.
	blockedDomainExpiryTTL = 30 * time.Minute
	// A deadline further away than this can only come from a period with
	// automatic expiry disabled, which records a date 100 years ahead.
	blockedDomainPermanentHorizon = 24 * time.Hour
)

type BlockedDomainService struct {
	mu       sync.Mutex
	path     string
	settings *config.Store
	now      func() time.Time
	entries  map[string]map[string]float64
	loadErr  error // immutable after construction, checked before any edit or runtime eviction
	// Old string lists have no timestamps. Save their first deadlines once,
	// otherwise every Agent restart grants another full quarantine period.
	legacyDeadlines bool
	// removals counts manual removals so a telemetry sample requested before
	// one of them can be recognized and dropped instead of restoring the record.
	removals uint64
	// evictRuntime runs commit after removing the records from a running engine.
	// It is set once while EngineService is constructed.
	evictRuntime func(params map[string]any, commit func() error) error
}

func NewBlockedDomainService(settings *config.Store) *BlockedDomainService {
	service := &BlockedDomainService{
		path:     filepath.Join(settingsDirectory(), "blocked_domains.json"),
		settings: settings,
		now:      time.Now,
		entries:  map[string]map[string]float64{},
	}
	service.loadErr = service.load()
	return service
}

// expiryChange is a record's state before enforceExpiryLocked changed it.
type expiryChange struct {
	adapter string
	domain  string
	expiry  float64
}

func (s *BlockedDomainService) List() (BlockedDomainSnapshot, error) {
	if s.loadErr != nil {
		return BlockedDomainSnapshot{}, s.loadErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	preferences := s.settings.Observation()
	changes := s.enforceExpiryLocked(preferences.BlockedDomainExpiry)
	if len(changes) > 0 || (preferences.BlockedDomainExpiry && s.legacyDeadlines) {
		if err := s.saveLocked(); err != nil {
			s.restoreExpiryLocked(changes)
			return BlockedDomainSnapshot{}, err
		}
	}
	snapshot := BlockedDomainSnapshot{
		Enabled: preferences.BlockedDomainBypass, UseExpiry: preferences.BlockedDomainExpiry,
		Entries: []BlockedDomainEntry{},
	}
	now := s.now()
	for adapter, domains := range s.entries {
		for domain, expiry := range domains {
			remaining := int64(expiry - float64(now.Unix()))
			if remaining < 0 {
				remaining = 0
			}
			snapshot.Entries = append(snapshot.Entries, BlockedDomainEntry{
				Adapter: adapter, Domain: domain, ExpiresAt: time.Unix(int64(expiry), 0),
				RemainingSeconds: remaining, Permanent: !preferences.BlockedDomainExpiry,
			})
		}
	}
	sort.Slice(snapshot.Entries, func(i, j int) bool {
		if snapshot.Entries[i].Adapter == snapshot.Entries[j].Adapter {
			return snapshot.Entries[i].Domain < snapshot.Entries[j].Domain
		}
		return snapshot.Entries[i].Adapter < snapshot.Entries[j].Adapter
	})
	return snapshot, nil
}

func (s *BlockedDomainService) Remove(adapter string, domain string) error {
	adapter = strings.TrimSpace(adapter)
	domain = normalizeDomain(domain)
	if adapter == "" || domain == "" {
		return errors.New("网卡与域名不能为空")
	}
	return s.commitRemoval(map[string]any{
		"remove": []map[string]string{{"adapter": adapter, "domain": domain}},
	}, func() {
		if domains := s.entries[adapter]; domains != nil {
			s.entries = maps.Clone(s.entries)
			domains = maps.Clone(domains)
			s.entries[adapter] = domains
			delete(domains, domain)
			if len(domains) == 0 {
				delete(s.entries, adapter)
			}
		}
	})
}

func (s *BlockedDomainService) Clear() error {
	return s.commitRemoval(map[string]any{"clear": true}, func() {
		s.entries = map[string]map[string]float64{}
	})
}

// commitRemoval tells a running engine first. A sample taken after that cannot
// contain the removed records, and one taken earlier is dropped by the removals
// count, so old telemetry cannot write them back.
func (s *BlockedDomainService) commitRemoval(params map[string]any, remove func()) error {
	if s.loadErr != nil {
		return s.loadErr
	}
	commit := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.removals++
		previous := s.entries
		remove()
		if err := s.saveLocked(); err != nil {
			s.entries = previous
			return err
		}
		return nil
	}
	if s.evictRuntime == nil {
		return commit()
	}
	return s.evictRuntime(params, commit)
}

// runtimeSampleToken must be read before requesting the telemetry passed to
// replaceRuntimeSample.
func (s *BlockedDomainService) runtimeSampleToken() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removals
}

func (s *BlockedDomainService) replaceRuntimeSample(token uint64, entries []BlockedDomainEntry, observed map[string]bool, useExpiry bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.settings.Observation()
	if token != s.removals || !current.BlockedDomainBypass || current.BlockedDomainExpiry != useExpiry {
		return nil
	}
	return s.replaceRuntimeLocked(entries, observed, useExpiry)
}

func (s *BlockedDomainService) ReplaceRuntime(entries []BlockedDomainEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replaceRuntimeLocked(entries, nil, s.settings.Observation().BlockedDomainExpiry)
}

// Core emits unique (adapter, domain) pairs in sorted order. On the common
// unchanged sample prove exact equality without allocating a second map.
// A partial, repeated, unsorted or expired set takes the normal merge path.
func (s *BlockedDomainService) unchangedSample(entries []BlockedDomainEntry, useExpiry bool, now time.Time) bool {
	count := 0
	for _, domains := range s.entries {
		count += len(domains)
	}
	if count != len(entries) {
		return false
	}
	horizon := now.Add(blockedDomainPermanentHorizon).Unix()
	for i, e := range entries {
		if i > 0 {
			prev := entries[i-1]
			if prev.Adapter > e.Adapter || (prev.Adapter == e.Adapter && prev.Domain >= e.Domain) {
				return false
			}
		}
		deadline := e.ExpiresAt.Unix()
		if e.ExpiresAt.IsZero() || (useExpiry && (deadline <= now.Unix() || deadline > horizon)) {
			return false
		}
		if expiry, ok := s.entries[e.Adapter][e.Domain]; !ok || expiry != float64(deadline) {
			return false
		}
	}
	return true
}

func (s *BlockedDomainService) replaceRuntimeLocked(entries []BlockedDomainEntry, observed map[string]bool, useExpiry bool) error {
	if s.loadErr != nil {
		return s.loadErr
	}
	now := s.now()
	if s.unchangedSample(entries, useExpiry, now) {
		return nil
	}
	next := make(map[string]map[string]float64)
	// A full replacement (nil scope) may mirror all links. A sample may
	// mirror only the adapters it observed. A disconnected or unselected
	// adapter keeps its records until their own deadlines.
	for adapter, domains := range s.entries {
		if useExpiry && (observed == nil || observed[adapter]) {
			continue
		}
		for domain, expiry := range domains {
			if useExpiry {
				if expiry <= float64(now.Unix()) {
					continue
				}
				if expiry > float64(now.Add(blockedDomainPermanentHorizon).Unix()) {
					expiry = float64(now.Add(blockedDomainExpiryTTL).Unix())
				}
			}
			if next[adapter] == nil {
				next[adapter] = make(map[string]float64, len(domains))
			}
			next[adapter][domain] = expiry
		}
	}
	for _, entry := range entries {
		adapter := strings.TrimSpace(entry.Adapter)
		domain := normalizeDomain(entry.Domain)
		if adapter == "" || domain == "" || entry.ExpiresAt.IsZero() {
			continue
		}
		if useExpiry && !entry.ExpiresAt.After(now) {
			continue
		}
		if next[adapter] == nil {
			next[adapter] = map[string]float64{}
		}
		expiry := float64(entry.ExpiresAt.Unix())
		if useExpiry && entry.ExpiresAt.After(now.Add(blockedDomainPermanentHorizon)) {
			// The engine has not received the policy yet. Keep an already limited
			// deadline so repeated samples neither extend it nor rewrite the file.
			expiry = float64(now.Add(blockedDomainExpiryTTL).Unix())
			if existing, ok := s.entries[adapter][domain]; ok && existing > float64(now.Unix()) && existing <= expiry {
				expiry = existing
			}
		}
		next[adapter][domain] = expiry
	}
	if blockedDomainMapsEqual(s.entries, next) {
		return nil
	}
	previous := s.entries
	s.entries = next
	if err := s.saveLocked(); err != nil {
		// Keep the last persisted state so an identical telemetry sample can
		// retry the write instead of being mistaken for a no-op.
		s.entries = previous
		return err
	}
	return nil
}

func (s *BlockedDomainService) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.path
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		legacy, legacyErr := legacyBlockedDomainsPath()
		if legacyErr == nil {
			path = legacy
			data, err = os.ReadFile(path)
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取域名隔离记录失败：%w", err)
	}
	records, legacy, err := decodeDomainRecords(data, s.now())
	if err != nil {
		return fmt.Errorf("域名隔离记录格式无效，请备份并修复 %s 后重启后台：%w", path, err)
	}
	// List persists any expiry changes on first use. Limiting permanent
	// records only in memory would reset their deadline on every restart.
	s.entries = records
	s.legacyDeadlines = legacy
	return nil
}

func decodeDomainRecords(data []byte, now time.Time) (map[string]map[string]float64, bool, error) {
	raw, err := jsonobject.Fields(data)
	if err != nil {
		return nil, false, err
	}
	records := make(map[string]map[string]float64, len(raw))
	hasLegacy := false
	legacyExpiry := float64(now.Add(blockedDomainExpiryTTL).Unix())
	for adapter, payload := range raw {
		if strings.TrimSpace(adapter) == "" {
			return nil, false, errors.New("隔离记录缺少网卡名称")
		}
		current := make(map[string]float64)
		records[adapter] = current
		if bytes.HasPrefix(bytes.TrimSpace(payload), []byte("[")) {
			var legacy []string
			if err := json.Unmarshal(payload, &legacy); err != nil {
				return nil, false, err
			}
			for _, domain := range legacy {
				if normalized := normalizeDomain(domain); normalized != "" {
					current[normalized] = legacyExpiry
					hasLegacy = true
				} else {
					return nil, false, errors.New("旧版隔离记录缺少域名")
				}
			}
			continue
		}
		values, err := jsonobject.Fields(payload)
		if err != nil {
			return nil, false, err
		}
		for name, rawExpiry := range values {
			domain := normalizeDomain(name)
			if _, duplicate := current[domain]; domain == "" || duplicate {
				return nil, false, errors.New("隔离记录中的域名为空或重复")
			}
			var expiry *float64
			if err := json.Unmarshal(rawExpiry, &expiry); err != nil || expiry == nil || *expiry < 0 || *expiry >= 253402300800 {
				return nil, false, errors.New("隔离记录的到期时间无效")
			}
			current[domain] = *expiry
		}
	}
	return records, hasLegacy, nil
}

// enforceExpiryLocked applies automatic expiry to the stored records: past
// deadlines are removed, and records made permanent while expiry was disabled
// get the normal lifetime from now on. It returns what it changed.
func (s *BlockedDomainService) enforceExpiryLocked(useExpiry bool) []expiryChange {
	if !useExpiry {
		return nil
	}
	current := s.now()
	now := float64(current.Unix())
	horizon := float64(current.Add(blockedDomainPermanentHorizon).Unix())
	limited := float64(current.Add(blockedDomainExpiryTTL).Unix())
	var changes []expiryChange
	for adapter, domains := range s.entries {
		for domain, expiry := range domains {
			switch {
			case expiry <= now:
				delete(domains, domain)
			case expiry > horizon:
				domains[domain] = limited
			default:
				continue
			}
			changes = append(changes, expiryChange{adapter: adapter, domain: domain, expiry: expiry})
		}
		if len(domains) == 0 {
			delete(s.entries, adapter)
		}
	}
	return changes
}

func (s *BlockedDomainService) restoreExpiryLocked(changes []expiryChange) {
	for _, entry := range changes {
		if s.entries[entry.adapter] == nil {
			s.entries[entry.adapter] = map[string]float64{}
		}
		s.entries[entry.adapter][entry.domain] = entry.expiry
	}
}

func (s *BlockedDomainService) saveLocked() error {
	data, err := json.MarshalIndent(s.entries, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化域名隔离记录失败：%w", err)
	}
	if err := atomicWriteFile(s.path, data, 0o600); err != nil {
		return fmt.Errorf("提交域名隔离记录失败：%w", err)
	}
	s.legacyDeadlines = false
	return nil
}

func normalizeDomain(value string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(value), "."))
}

func blockedDomainMapsEqual(left map[string]map[string]float64, right map[string]map[string]float64) bool {
	if len(left) != len(right) {
		return false
	}
	for adapter, leftDomains := range left {
		rightDomains, exists := right[adapter]
		if !exists || len(leftDomains) != len(rightDomains) {
			return false
		}
		for domain, expiry := range leftDomains {
			if rightDomains[domain] != expiry {
				return false
			}
		}
	}
	return true
}

func legacyBlockedDomainsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".hypomux", "blocked_domains.json"), nil
}
