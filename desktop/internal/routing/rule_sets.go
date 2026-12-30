package routing

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
)

const (
	// RuleSetMaxCount bounds how many external rule-sets a profile may hold.
	// Each one adds a rule-set definition to the pinned sing-box configuration,
	// so the limit keeps a mistaken subscription loop from growing startup cost.
	RuleSetMaxCount    = 16
	ruleSetNameMaxLen  = 64
	ruleSetURLMaxLen   = 2048
	ruleSetPriorityMin = 0
	ruleSetPriorityMax = 999
)

const (
	RuleSetFormatSingBoxSource = "singbox-source"
	RuleSetFormatClashProvider = "clash-provider"
)

// RuleSet is one external domain category list bound to a single outbound. It
// stays one row in the UI: its entries never expand into RoutingRule values.
// Fields beginning at PendingDownload are ingestion status, not user intent, and are kept in
// settings so a restart can show them without a second persistence path.
type RuleSet struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	URL           string `json:"url"`
	Outbound      string `json:"outbound"`
	Priority      int    `json:"priority,omitempty"`
	ManualFirst   bool   `json:"manual_first,omitempty"`
	IntervalHours int    `json:"interval_hours,omitempty"`
	Disabled      bool   `json:"disabled,omitempty"`

	// PendingDownload distinguishes a new or changed URL from a legacy
	// profile that may legitimately have a source without a stored digest.
	PendingDownload bool `json:"pending_download,omitempty"`
	// UpdatedAt is the last content change. CheckedAt also records errors and 304s.
	CheckedAt     int64  `json:"checked_at,omitempty"`
	LastSuccessAt int64  `json:"last_success_at,omitempty"`
	UpdatedAt     int64  `json:"updated_at,omitempty"`
	ETag          string `json:"etag,omitempty"`
	LastModified  string `json:"last_modified,omitempty"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
	Format        string `json:"format,omitempty"`
	EntryCount    int    `json:"entry_count,omitempty"`
	IgnoredCount  int    `json:"ignored_count,omitempty"`
	LastError     string `json:"last_error,omitempty"`
}

// Editable excludes cache metadata and job timestamps from edit revisions.
func (s RuleSet) Editable() RuleSet {
	return RuleSet{ID: s.ID, Name: s.Name, URL: s.URL, Outbound: s.Outbound, Priority: s.Priority, Disabled: s.Disabled, ManualFirst: s.ManualFirst, IntervalHours: s.IntervalHours}
}

func ValidateRuleSets(sets []RuleSet) error {
	if len(sets) > RuleSetMaxCount {
		return fmt.Errorf("外部规则集最多 %d 个，当前 %d 个", RuleSetMaxCount, len(sets))
	}
	seen := make(map[string]struct{}, len(sets))
	for index, set := range sets {
		if strings.TrimSpace(set.ID) == "" {
			return fmt.Errorf("第 %d 个外部规则集缺少标识", index+1)
		}
		if set.ID != strings.TrimSpace(set.ID) {
			return fmt.Errorf("第 %d 个外部规则集标识包含首尾空白", index+1)
		}
		if _, exists := seen[set.ID]; exists {
			return fmt.Errorf("外部规则集标识重复：%s", set.ID)
		}
		seen[set.ID] = struct{}{}
		name := strings.TrimSpace(set.Name)
		if name == "" || len([]rune(name)) > ruleSetNameMaxLen {
			return fmt.Errorf("外部规则集名称必须是 1–%d 个字符", ruleSetNameMaxLen)
		}
		if err := ValidateSourceURL(set.URL); err != nil {
			return fmt.Errorf("外部规则集 %s：%w", name, err)
		}
		if !ValidOutbound(set.Outbound) {
			return fmt.Errorf("外部规则集 %s 引用了未知出口通道", name)
		}
		if set.IntervalHours < 0 || set.IntervalHours > 8760 {
			return fmt.Errorf("外部规则集 %s 的更新间隔必须为 0–8760 小时", name)
		}
		if set.Priority < ruleSetPriorityMin || set.Priority > ruleSetPriorityMax {
			return fmt.Errorf("外部规则集 %s 的优先级必须是 %d–%d 的整数", name, ruleSetPriorityMin, ruleSetPriorityMax)
		}
	}
	return nil
}

// ValidateRuleSetOutbounds checks subscription bindings before startup:
// an enabled list bound to a deselected adapter would otherwise emit a route
// rule pointing at an outbound the generated configuration never declares.
func ValidateRuleSetOutbounds(sets []RuleSet, adapters []adapters.View) error {
	available := AvailableOutbounds(adapters)
	for index, set := range sets {
		if set.Disabled {
			continue
		}
		if _, ok := available[set.Outbound]; !ok {
			return fmt.Errorf("第 %d 个外部规则集引用了未启用或不可用的网卡出口：%s", index+1, set.Outbound)
		}
	}
	return nil
}

func BindingPath(directory string, set RuleSet) (string, string) {
	digest := sha256.Sum256([]byte("hypomux-ext\x00" + strings.TrimSpace(set.ID)))
	suffix := hex.EncodeToString(digest[:8])
	return "hypomux-ext-" + suffix, filepath.Join(directory, "ext-"+suffix+".json")
}

// SourcePath is the normalized subscription payload an update
// published. The watched rule-set file above is recomposed from it on every plan
// write so manual-rule carve-outs stay in sync without refetching.
func SourcePath(directory string, set RuleSet) string {
	_, path := BindingPath(directory, set)
	return strings.TrimSuffix(path, ".json") + ".source.json"
}

// Declaration is the declaration the pinned main configuration was
// built with: one row per referenced set. Membership, outbound and priority all
// feed the restart check — the first two change the pinned route rules, and the
// last one only reorders content-level carve-outs, so a priority edit stays hot.
type Declaration struct {
	Tag      string `json:"tag"`
	Outbound string `json:"outbound"`
	Priority int    `json:"priority"`
}

func Declarations(sets []RuleSet) []Declaration {
	records := make([]Declaration, 0, len(sets))
	for _, set := range sets {
		tag, _ := BindingPath("", set)
		records = append(records, Declaration{
			Tag: tag, Outbound: set.Outbound, Priority: set.Priority,
		})
	}
	sort.Slice(records, func(i, j int) bool { return records[i].Tag < records[j].Tag })
	return records
}

func SameDeclarations(left, right []Declaration) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		// Priority is recorded for observability but deliberately not compared:
		// it only orders content-level carve-outs, which hot reload applies, so
		// a priority edit must never pin the engine to a restart.
		if left[index].Tag != right[index].Tag || left[index].Outbound != right[index].Outbound {
			return false
		}
	}
	return true
}

// ValidateSourceURL only checks the address shape. Host resolution and
// the private-address guard happen at dial time so a rebinding response cannot
// pass a stored-configuration check and then point somewhere internal.
func ValidateSourceURL(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("订阅地址不能为空")
	}
	if len(value) > ruleSetURLMaxLen {
		return fmt.Errorf("订阅地址不能超过 %d 个字符", ruleSetURLMaxLen)
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return errors.New("订阅地址无法解析")
	}
	if parsed.Scheme != "https" {
		return errors.New("订阅地址必须使用 HTTPS")
	}
	if parsed.Hostname() == "" || parsed.Opaque != "" || parsed.User != nil || parsed.Fragment != "" {
		return errors.New("订阅地址必须是干净的 HTTPS 地址，不能包含凭据或片段")
	}
	return nil
}

// DecodeSource reads the normalized, local copy. A provider may supply
// unsupported entries, but any such entry in a published cache indicates
// damage. Do not silently load only part of a routing policy.
func DecodeSource(data []byte) ([]SourceRule, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("规则集缓存不是有效的 UTF-8 文本")
	}
	result, err := parseSingBoxSourceSubscription(data)
	if err != nil {
		return nil, fmt.Errorf("外部规则集缓存无效：%w", err)
	}
	if result.Ignored != 0 {
		return nil, errors.New("外部规则集缓存包含无效条目，请重新更新")
	}
	return result.Rules, nil
}
