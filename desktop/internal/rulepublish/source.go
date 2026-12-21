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
}

func (p *Publisher) ReadSource(set routing.RuleSet) ([]routing.SourceRule, error) {
	if set.PendingDownload {
		return nil, os.ErrNotExist
	}
	p.mu.RLock()
	data, err := os.ReadFile(routing.SourcePath(p.directory, set))
	p.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	return decodeSource(set, data)
}

func decodeSource(set routing.RuleSet, data []byte) ([]routing.SourceRule, error) {
	if set.ContentSHA256 != "" && set.ContentSHA256 != routing.Digest(data) {
		return nil, fmt.Errorf("规则集 %s 的本地缓存与已保存摘要不符，请重新更新", set.Name)
	}
	return routing.DecodeSource(data)
}

// loadSources applies a pending subscription to the in-memory candidate only.
// For a hot refresh keep the outbound pinned by the running configuration.
func (p *Publisher) loadSources(sets []routing.RuleSet, pinned *routing.Manifest, verified routing.Sources) ([]routing.RuleSet, routing.Sources, error) {
	declared := map[string]string{}
	if pinned != nil {
		for _, record := range pinned.ExternalSets {
			declared[record.Tag] = record.Outbound
		}
	}
	live := make([]routing.RuleSet, 0, len(sets))
	payloads := make(routing.Sources, len(sets))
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
		items, ok := verified[set.ID]
		if !ok {
			data, err := os.ReadFile(routing.SourcePath(p.directory, set))
			if errors.Is(err, os.ErrNotExist) && set.ContentSHA256 == "" {
				continue
			}
			if err != nil {
				return nil, nil, fmt.Errorf("读取规则集 %s 的本地缓存失败，请重新更新：%w", set.Name, err)
			}
			items, err = decodeSource(set, data)
			if err != nil {
				return nil, nil, err
			}
		}
		payloads[set.ID] = items
		live = append(live, set)
	}
	return live, payloads, nil
}
