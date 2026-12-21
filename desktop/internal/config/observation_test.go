package config

import (
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
)

func BenchmarkObservationPreferences(b *testing.B) {
	cfg := &Store{settings: Defaults()}
	cfg.settings.RoutingRules = make([]routing.Rule, 10000)
	b.Run("FullProfile", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = cfg.Cached()
		}
	})
	b.Run("Sampling", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_ = cfg.Observation()
		}
	})
}
