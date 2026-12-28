package config

import (
	"fmt"
)

// CommitApprovedStrategy changes only the requested strategy. The CLI cannot
// rewrite membership or assign default weights to newly enumerated devices.
// Re-check authorization under the writer lock after any live Core operation.
func (s *Store) CommitApprovedStrategy(expected Revisions, strategy string) error {
	strategy, err := NormalizeStrategy(strategy, false)
	if err != nil {
		return err
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	if s.settings.DisableExternalControl || s.settings.DisableCLIConfigure || expected.Automation != s.revisions.Automation ||
		!s.revisions.SamePlan(expected, s.settings.Mode) {
		return ErrPlanChanged
	}
	next := s.settings
	next.Strategy = strategy
	next.Weighted = strategy == "weighted"
	return s.commitLocked(next)
}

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
