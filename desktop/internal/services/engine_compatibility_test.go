package services

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestCompatibilityFallbackIsSessionScoped(t *testing.T) {
	s := &EngineService{}
	cfg := config.Profile{Settings: config.Settings{Mode: "tun", StrictRoute: true, DNSPolicy: "auto"}}
	dns := compatibilityEvent{dns: &dnsFallbackEvent{Policy: "auto"}}
	wfp := compatibilityEvent{wfpError: "WFP strict route filter rejected"}
	for _, policy := range []string{"custom", "dot"} {
		manual := cfg
		manual.DNSPolicy = policy
		if s.compatibility.accept(dns, manual) || s.compatibility.accept(compatibilityEvent{dns: &dnsFallbackEvent{Policy: policy}}, cfg) {
			t.Fatalf("overrode explicit DNS policy %q", policy)
		}
	}
	if s.compatibility.accept(compatibilityEvent{wfpError: "device unavailable"}, cfg) {
		t.Fatal("ordinary failure triggered a WFP downgrade")
	}
	if !s.compatibility.accept(dns, cfg) || s.compatibility.accept(dns, cfg) {
		t.Fatal("DNS recovery must run once per session")
	}
	s.compatibility.cancel = func() {}
	s.resetCompatibilityLocked()
	if s.compatibility.accept(wfp, cfg) || !s.compatibility.dnsFallback {
		t.Fatal("a second restart overlapped the first")
	}
	s.compatibility.cancel = nil
	if !s.compatibility.accept(wfp, cfg) || s.compatibility.accept(wfp, cfg) {
		t.Fatal("WFP recovery must run once per session")
	}
	s.runtimeBindingRefresh = true
	s.resetCompatibilityLocked()
	if !s.compatibility.dnsFallback || !s.compatibility.wfpFallback {
		t.Fatal("automatic rebind lost compatibility state")
	}
	s.runtimeBindingRefresh = false
	s.resetCompatibilityLocked()
	if s.compatibility.dnsFallback || s.compatibility.wfpFallback {
		t.Fatal("explicit start retained previous downgrades")
	}
}

func TestCompatibilityIgnoresInactiveSessionsAndManualDNS(t *testing.T) {
	cfg := config.Defaults()
	cfg.Mode = "tun"
	cfg.StrictRoute = true
	cfg.DNSPolicy = "dot"
	cfg.DoTServers = []string{"tls://dns.example:853"}
	s := &EngineService{runtimeBindingEnabled: true, runtimeBindingMode: "proxy",
		settings:      testProfile(t, cfg),
		lifecycleGate: make(chan struct{}, 1)}
	s.recoverCompatibility(compatibilityEvent{wfpError: "WFP failure"})
	s.runtimeBindingMode = "tun"
	s.recoverCompatibility(compatibilityEvent{dns: &dnsFallbackEvent{Policy: "auto"}})
	if s.compatibility.wfpFallback || s.compatibility.dnsFallback {
		t.Fatal("unrelated event changed the active session")
	}
	ctx, cancel := context.WithCancel(t.Context())
	s.compatibility.cancel = cancel
	s.cancelRuntimeBindingRefresh()
	if ctx.Err() == nil {
		t.Fatal("stop did not revoke a compatibility restart")
	}
}

func TestCompatibilityRestartKeepsOwnedHotspotAndRespectsStop(t *testing.T) {
	for _, scenario := range []string{"restore", "missing_exit", "hotspot_stop", "user_stop", "stop_during_scan", "worker_failure", "start_failure"} {
		t.Run(scenario, func(t *testing.T) {
			cfg, inventory := testLinkPlan()
			cfg.DNSEgressMode, cfg.DNSAdapterID = config.DNSEgressAdapter, inventory[1].ID
			original := HotspotConfig{SSID: "owned", Password: "private-test-key", Band: "auto"}
			s := &EngineService{
				runtimeBindingEnabled: true, runtimeBindingMode: "tun",
				settings: testProfile(t, cfg), lifecycleGate: make(chan struct{}, 1),
				hotspot: &hotspotSession{config: original, status: HotspotStatus{State: "running"}},
			}
			s.runtimeAdapters = func() ([]AdapterView, error) {
				switch scenario {
				case "missing_exit":
					return inventory[:1], nil
				case "stop_during_scan":
					select {
					case s.lifecycleGate <- struct{}{}:
						s.releaseLifecycle()
					default:
						t.Fatal("compatibility scan blocked a user stop")
					}
					s.cancelRuntimeBindingRefresh()
				}
				return inventory, nil
			}
			var stops, starts, restores int
			dns := compatibilityEvent{dns: &dnsFallbackEvent{Policy: "auto"}}
			actions := runtimeBindingActions{
				stop: func(context.Context) error {
					stops++
					s.hotspot = nil
					if scenario == "user_stop" {
						s.cancelRuntimeBindingRefresh()
					}
					return nil
				},
				start: func(_ context.Context, mode string) error {
					starts++
					if mode != "tun" || !s.compatibility.dnsFallback {
						t.Fatal("lost the selected policy before restart")
					}
					if scenario == "hotspot_stop" {
						finish := s.hotspotLifecycle.BeginStop()
						finish()
					}
					if scenario == "start_failure" {
						return errors.New("unavailable")
					}
					return nil
				},
				hotspot: func(_ context.Context, config HotspotConfig) error {
					restores++
					if config != original {
						t.Fatal("did not retain the running hotspot")
					}
					if scenario == "worker_failure" {
						return errors.New(original.Password)
					}
					return nil
				},
			}
			s.restartForCompatibility(dns, actions)
			if s.compatibility.cancel != nil {
				t.Fatal("restart still active")
			}
			switch scenario {
			case "missing_exit", "stop_during_scan":
				if stops+starts+restores != 0 || s.compatibility.dnsFallback {
					t.Fatal("invalid restart spent a fallback or tore down a working session")
				}
				if scenario == "missing_exit" && !strings.Contains(s.compatibility.notice, "DNS") {
					t.Fatal("no reason for blocked restart")
				}
			case "user_stop":
				if stops != 1 || starts+restores != 0 || s.compatibility.notice != "" {
					t.Fatal("user stop lost priority")
				}
			default:
				s.restartForCompatibility(dns, actions)
				want := 1
				if scenario == "hotspot_stop" || scenario == "start_failure" {
					want = 0
				}
				if starts != 1 || stops != 1 || restores != want {
					t.Fatal("invalid restart sequence", stops, starts, restores)
				}
				if scenario == "worker_failure" && (!strings.Contains(s.compatibility.notice, "热点") || strings.Contains(s.compatibility.notice, original.Password)) {
					t.Fatal("hotspot failure not reported safely")
				}
			}
		})
	}
}

func TestWFPCompatibilityClassifierIsStrict(t *testing.T) {
	for _, message := range []string{
		"FwpmEngineOpen0 failed",
		"Windows Filtering Platform provider unavailable",
		"BFE service is stopped",
		"WFP strict route filter rejected",
	} {
		if !isWFPCompatibilityError(message) {
			t.Fatalf("expected WFP compatibility error: %q", message)
		}
	}
	for _, message := range []string{
		"adapter disconnected",
		"configuration file missing",
		"ordinary upstream timeout",
		"process exited with code 1",
	} {
		if isWFPCompatibilityError(message) {
			t.Fatalf("ordinary failure was misclassified as WFP: %q", message)
		}
	}
}
