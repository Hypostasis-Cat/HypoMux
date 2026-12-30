package rulepublish

import (
	"errors"
	"fmt"
	"os"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

// Source is an already normalized subscription to include in this commit.
// An HTTP 304 requires the previously checked source to still be readable.
type Source struct {
	Set         routing.RuleSet
	Data        []byte
	NotModified bool
	// Repair permits staging a replacement for a missing source while
	// other damaged sources still prevent a complete publication.
	Repair bool
}

func (p *Publisher) ReadSource(set routing.RuleSet) ([]routing.SourceRule, error) {
	if set.PendingDownload {
		return nil, os.ErrNotExist
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.readCached(set)
}

func decodeSource(set routing.RuleSet, data []byte) ([]routing.SourceRule, error) {
	if set.ContentSHA256 != "" && set.ContentSHA256 != routing.Digest(data) {
		return nil, fmt.Errorf("规则集 %s 的本地缓存与已保存摘要不符，请重新更新", set.Name)
	}
	return routing.DecodeSource(data)
}

// CheckSource does not populate the decoded cache for a verified live plan.
// The digest is still checked against disk on every call.
func (p *Publisher) CheckSource(set routing.RuleSet) error {
	if set.PendingDownload {
		return os.ErrNotExist
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.checkSource(set)
}

func (p *Publisher) checkSource(set routing.RuleSet) error {
	if set.ContentSHA256 != "" && p.plan.sources[set.ID] == set.ContentSHA256 &&
		sameFileContent(routing.SourcePath(p.directory, set), set.ContentSHA256) {
		return nil
	}
	_, err := p.readCached(set)
	return err
}

// For a hot refresh keep only the references and exits pinned at launch.
func (p *Publisher) candidates(sets []routing.RuleSet, pinned *routing.Manifest) []routing.RuleSet {
	declared := map[string]string{}
	if pinned != nil {
		for _, record := range pinned.ExternalSets {
			declared[record.Tag] = record.Outbound
		}
	}
	live := make([]routing.RuleSet, 0, len(sets))
	for _, set := range sets {
		if set.Disabled || set.PendingDownload {
			continue
		}
		if pinned != nil {
			tag, _ := routing.BindingPath(p.directory, set)
			outbound, ok := declared[tag]
			if !ok {
				continue
			}
			set.Outbound = outbound
		}
		live = append(live, set)
	}
	return live
}

func (p *Publisher) loadSources(sets []routing.RuleSet, pinned *routing.Manifest, verified routing.Sources) ([]routing.RuleSet, routing.Sources, error) {
	live := p.candidates(sets, pinned)
	loaded := live[:0]
	payloads := make(routing.Sources, len(live))
	for _, set := range live {
		items, ok := verified[set.ID]
		if !ok {
			var err error
			items, err = p.readCached(set)
			if errors.Is(err, os.ErrNotExist) && set.ContentSHA256 == "" {
				continue
			}
			if err != nil {
				return nil, nil, fmt.Errorf("读取规则集 %s 的本地缓存失败，请重新更新：%w", set.Name, err)
			}
		}
		payloads[set.ID] = items
		loaded = append(loaded, set)
	}
	return loaded, payloads, nil
}

// Inspect differentiates pending, broken and not-yet-declared subscriptions
// without persisting runtime status or accepting client-supplied health data.
func (p *Publisher) Inspect(sets []routing.RuleSet) (issues map[string]string, restart []string, pinnedOutbounds map[string]string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	manifest, manifestErr := p.readManifest()
	pinned := map[string]string{}
	for _, d := range manifest.ExternalSets {
		pinned[d.Tag] = d.Outbound
	}
	for _, set := range sets {
		if set.PendingDownload {
			continue
		}
		if err := p.checkSource(set); err != nil {
			if errors.Is(err, os.ErrNotExist) && set.ContentSHA256 == "" && set.EntryCount == 0 {
				continue
			}
			if issues == nil {
				issues = make(map[string]string)
			}
			issues[set.ID] = "缓存缺失或损坏，请重新下载"
			continue
		}
		tag, _ := routing.BindingPath(p.directory, set)
		if old := pinned[tag]; !set.Disabled && manifestErr == nil && old != set.Outbound {
			restart = append(restart, set.ID)
			// Newly added subscriptions have no binding in the launch plan.
			if old != "" {
				if pinnedOutbounds == nil {
					pinnedOutbounds = make(map[string]string)
				}
				pinnedOutbounds[set.ID] = old
			}
		}
	}
	return issues, restart, pinnedOutbounds
}

func (p *Publisher) Lookup(target string, rules []routing.Rule, sets []routing.RuleSet, fallback string) (routing.Lookup, error) {
	p.mu.RLock()
	live, payloads, err := p.loadSources(sets, nil, nil)
	p.mu.RUnlock()
	if err != nil {
		return routing.Lookup{}, err
	}
	return routing.LookupDestination(target, rules, live, payloads, fallback)
}
