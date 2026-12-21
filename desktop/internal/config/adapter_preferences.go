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

func (s Profile) Preferences() adapters.Preferences {
	return adapters.Preferences{Selected: s.SelectedAdapterIDs, Allowed: s.AllowedAdapterIDs, Weights: s.AdapterWeights}
}
