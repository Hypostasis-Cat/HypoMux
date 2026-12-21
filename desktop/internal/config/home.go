package config

import (
	"fmt"
)

func (s *Store) UpdateSelectedAdapters(ids []string) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	next := Clone(s.settings)
	next.SelectedAdapterIDs = UniqueNonEmpty(ids)
	return s.commitLocked(next)
}

func (s *Store) UpdateHome(
	mode string,
	weighted bool,
	selectedIDs []string,
	weights map[string]int,
) (Profile, error) {
	return s.UpdateHomeStrategy(mode, weighted, selectedIDs, weights, "")
}

func (s *Store) UpdateHomeStrategy(mode string, weighted bool, selectedIDs []string, weights map[string]int, strategy string) (Profile, error) {
	strategy, err := NormalizeStrategy(strategy, weighted)
	if err != nil {
		return Profile{}, err
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	if mode != "proxy" && mode != "tun" {
		return Profile{}, fmt.Errorf("不支持的运行模式：%s", mode)
	}
	cleanWeights := make(map[string]int, len(weights))
	for id, weight := range weights {
		if weight < AdapterWeightMin || weight > AdapterWeightMax {
			return Profile{}, fmt.Errorf("网卡 %s 的调度权重必须在 %d–%d 之间", id, AdapterWeightMin, AdapterWeightMax)
		}
		cleanWeights[id] = weight
	}
	next := Clone(s.settings)
	next.Mode = mode
	next.Strategy = strategy
	next.Weighted = strategy == "weighted"
	next.SelectedAdapterIDs = UniqueNonEmpty(selectedIDs)
	next.AdapterWeights = cleanWeights
	if err := s.commitLocked(next); err != nil {
		return Profile{}, err
	}
	return Clone(s.settings), nil
}
