package services

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestTUNRuntimePublishesCommittedChannelsAndFallbackTogether(t *testing.T) {
	service := &EngineService{settings: config.Open(t.TempDir(), config.Autostart{})}
	attempt := startAttempt{service: service, mode: "tun", stagedTUN: tunRuntime{
		endpoint: "127.0.0.1:23100", clash: clashAPIConfig{Endpoint: "127.0.0.1:23101", Secret: "example"},
		ipv4OnlyFallback: true, outbound: "direct", dns: dnsResolveResult{Adapter: "Wi-Fi"},
	}}
	attempt.stagedTUN.setConnectivityOutcome(errors.New("limited probe"))
	if service.activeTUN.endpoint != "" || service.activeTUN.clash.Secret != "" || service.activeTUN.notice != "" {
		t.Fatal("uncommitted launch escaped")
	}
	snap, err := attempt.publish(t.Context())
	if err != nil || !snap.IPv4OnlyFallback || !strings.Contains(snap.Reason, ipv4TUNFallbackNotice) || !strings.Contains(snap.Reason, "实际访问") {
		t.Fatal(snap, err)
	}
	// Next-launch changes cannot suppress monitoring of this tunnel.
	next := service.settings.Cached()
	next.Mode = "proxy"
	next.ForceTUNBypass = true
	if _, err := service.settings.UpdateHomeStrategy(next.Mode, next.Weighted, next.SelectedAdapterIDs, next.AdapterWeights, next.Strategy); err != nil {
		t.Fatal(err)
	}
	if _, err := service.settings.UpdateFields(next.Settings, []string{"force_tun_connectivity_bypass"}); err != nil {
		t.Fatal(err)
	}
	now := service.activeTUN.lastCheck
	if _, ok := service.beginTUNProbe(t.Context(), now.Add(29*time.Second)); ok {
		t.Fatal("probe before cadence")
	}
	probe, ok := service.beginTUNProbe(t.Context(), now.Add(30*time.Second))
	if !ok {
		t.Fatal("saved settings changed active probe")
	}
	defer probe.cancel()
	if probe.dns.Adapter != "Wi-Fi" || probe.endpoint != attempt.stagedTUN.endpoint || probe.outbound != "direct" {
		t.Fatal("mixed probe settings")
	}
	if _, ok := service.beginTUNProbe(t.Context(), now.Add(time.Minute)); ok {
		t.Fatal("overlapping probe")
	}
	if !service.finishTUNProbe(probe, nil) || service.activeTUN.notice != "" {
		t.Fatal("recovery did not clear notice")
	}
	service.clearTUNResourcesLocked()
	if service.activeTUN.endpoint != "" || service.activeTUN.clash.Secret != "" || service.activeTUN.ipv4OnlyFallback || service.activeTUN.dns.Adapter != "" {
		t.Fatal("TUN session leaked into idle state")
	}
}

func TestTUNProbeDiscardedAfterRestartReusesEndpoint(t *testing.T) {
	s := &EngineService{runtimeBindingEnabled: true, runtimeBindingMode: "tun"}
	now := time.Now()
	s.activeTUN = tunRuntime{endpoint: "127.0.0.1:23100"}
	old, ok := s.beginTUNProbe(t.Context(), now)
	if !ok {
		t.Fatal("missing probe")
	}
	defer old.cancel()
	s.beginTransitionLocked("stopping")
	if old.ctx.Err() != context.Canceled {
		t.Fatal("stop left probe running")
	}
	s.clearTUNResourcesLocked()
	s.beginTransitionLocked("starting")
	s.activeTUN = tunRuntime{endpoint: old.endpoint, notice: "current"}
	s.clearTransition("starting")
	fresh, ok := s.beginTUNProbe(t.Context(), now)
	if !ok {
		t.Fatal("missing fresh probe")
	}
	defer fresh.cancel()
	if s.finishTUNProbe(old, errors.New("late")) || s.activeTUN.notice != "current" || s.activeTUN.cancelProbe == nil {
		t.Fatal("old probe updated the new session")
	}
	if !s.finishTUNProbe(fresh, nil) || s.activeTUN.notice != "" {
		t.Fatal("new probe rejected")
	}
	s.activeTUN.bypass = true
	if _, ok := s.beginTUNProbe(t.Context(), now.Add(time.Minute)); ok {
		t.Fatal("bypass session started a probe")
	}
}
