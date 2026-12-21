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

// One tray refresh and the policy reads of a telemetry reconciliation.
func BenchmarkResidentPreferences(b *testing.B) {
	cfg := &Store{settings: Defaults()}
	cfg.settings.RoutingRules = make([]routing.Rule, 10000)
	b.Run("FullProfile", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			tray := cfg.Cached()
			policy := cfg.Cached()
			_ = tray.Language
			_ = tray.SystemProxyTakeover
			_ = policy.BlockedDomainBypass
			_ = cfg.Cached().BlockedDomainExpiry
		}
	})
	b.Run("Scalar", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			tray := cfg.Observation()
			policy := cfg.Observation()
			_ = tray.Language
			_ = tray.SystemProxyTakeover
			_ = policy.BlockedDomainBypass
			_ = cfg.Observation().BlockedDomainExpiry
		}
	})
}

func TestObservationFollowsScalarPreferencesWithoutCopyingRules(t *testing.T) {
	cfg := &Store{settings: Defaults()}
	cfg.settings.RoutingRules = make([]routing.Rule, 10000)
	cfg.settings.Language = "en"
	cfg.settings.BlockedDomainBypass = true
	cfg.settings.SteamCDNEnabled = true
	cfg.revisions.Network = 9
	view, revision := cfg.ObserveWithRevisions()
	if view != cfg.Observation() || revision != cfg.revisions {
		t.Fatal("observation and revision differ from committed profile")
	}
	if view.Language != "en" || !view.SystemProxyTakeover || !view.BlockedDomainBypass || !view.BlockedDomainExpiry || !view.SteamCDNEnabled {
		t.Fatal(view)
	}
	if allocs := testing.AllocsPerRun(10, func() { _ = cfg.Observation() }); allocs != 0 {
		t.Fatalf("resident preference read allocated %g objects", allocs)
	}
}
