package config

import (
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
)

// A periodic interface scan needs just selection, permission and weight.
// Read them together without cloning routing rules or subscriptions.
func (s *Store) ApplyPreferences(inventory []adapters.View) []adapters.View {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings.Preferences().Apply(inventory)
}

// ObservedLinks also retains selected IDs missing from this observation.
// These placeholders are display-only and never enter a network plan.
func (s *Store) ObservedLinks(inventory []adapters.View) []adapters.View {
	s.mu.RLock()
	defer s.mu.RUnlock()
	prefs := s.settings.Preferences()
	seen := make(map[string]bool, len(inventory))
	for _, row := range inventory {
		seen[row.ID] = true
	}
	for _, id := range prefs.Selected {
		if !seen[id] {
			inventory = append(inventory, adapters.View{ID: id, Kind: "unknown"})
		}
	}
	return prefs.Apply(inventory)
}

func (s Profile) Preferences() adapters.Preferences {
	return adapters.Preferences{Selected: s.SelectedAdapterIDs, Allowed: s.AllowedAdapterIDs, Weights: s.AdapterWeights}
}
