package config

import (
	"errors"
	"slices"
)

// NetworkEdit operates only on pre-authorized adapter IDs. Nil selection
// preserves the current pool, including devices not visible to the last scan.
type NetworkEdit struct {
	Mode, Strategy string
	Selected       []string
	Weights        map[string]int
}

var ErrInvalidNetworkEdit = errors.New("请检查运行模式、调度策略、已授权网卡和所选网卡的权重")

// Apply is shared by the preview and the writer. No granting, forgetting,
// credential changes or network side effects are possible through this type.
func (e NetworkEdit) Apply(current Profile) (Profile, error) {
	next := Clone(current)
	if e.Mode != "" {
		if e.Mode != "tun" && e.Mode != "proxy" {
			return Profile{}, ErrInvalidNetworkEdit
		}
		next.Mode = e.Mode
	}
	if e.Strategy != "" {
		strategy, err := NormalizeStrategy(e.Strategy, false)
		if err != nil || strategy != e.Strategy {
			return Profile{}, ErrInvalidNetworkEdit
		}
		next.Strategy, next.Weighted = strategy, strategy == "weighted"
	}
	if e.Selected != nil {
		if len(e.Selected) == 0 || len(e.Selected) != len(UniqueNonEmpty(e.Selected)) {
			return Profile{}, ErrInvalidNetworkEdit
		}
		allowed := AllowedExits(current)
		for _, id := range e.Selected {
			if !slices.Contains(allowed, id) {
				return Profile{}, ErrInvalidNetworkEdit
			}
		}
		next.SelectedAdapterIDs = slices.Clone(e.Selected)
	}
	for id, weight := range e.Weights {
		if !slices.Contains(next.SelectedAdapterIDs, id) || weight < AdapterWeightMin || weight > AdapterWeightMax {
			return Profile{}, ErrInvalidNetworkEdit
		}
		if next.AdapterWeights == nil {
			next.AdapterWeights = make(map[string]int)
		}
		next.AdapterWeights[id] = weight
	}
	return next, nil
}

// Compare again under the writer lock. Failure after a live Core change
// triggers commitScheduling's existing compensation transaction.
func (s *Store) CommitApprovedNetwork(expected Revisions, edit NetworkEdit) error {
	s.writer.Lock()
	defer s.writer.Unlock()
	if s.settings.DisableExternalControl || s.settings.DisableCLIConfigure || expected.Automation != s.revisions.Automation ||
		!s.revisions.SamePlan(expected, "tun") {
		return ErrPlanChanged
	}
	next, err := edit.Apply(s.settings)
	if err != nil {
		return err
	}
	return s.commitLocked(next)
}
