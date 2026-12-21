package services

import (
	"errors"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

func TestApprovedStartPreservesPendingRecovery(t *testing.T) {
	for _, scenario := range []string{"current", "changed_device", "changed_version"} {
		t.Run(scenario, func(t *testing.T) {
			s := testPreflightEngine(t)
			links, _ := s.runtimeAdapters()
			approved := ApprovedPlan{Revisions: s.settings.Revisions(), Adapters: PinAdapterConsent(links)}
			switch scenario {
			case "changed_device":
				links[0].IfIndex++
			case "changed_version":
				approved.Network++
			}
			// The old pool has stopped. Its scheduled retry still owns the
			// hotspot intent and the restart budget of the original session.
			now := time.Now()
			hotspot := &HotspotConfig{SSID: "owned"}
			recovery := &runtimeBindingRecovery{hotspot: hotspot, failures: 2, retryAt: now.Add(time.Minute)}
			s.runtimeBindingRecovery, s.runtimeBindingEnabled = recovery, true
			s.runtimeBindingRestarts = []time.Time{now}
			s.recoveryIntent = 9
			if _, err := s.StartChecked(t.Context(), "tun", &approved); err == nil {
				t.Fatal("automation superseded pending recovery")
			}
			if s.runtimeBindingRecovery != recovery || recovery.hotspot != hotspot || !s.runtimeBindingEnabled ||
				s.recoveryIntent != 9 || len(s.runtimeBindingRestarts) != 1 || !s.runtimeBindingRestarts[0].Equal(now) ||
				!s.tun.Latest().CheckedAt.IsZero() || s.runtimeGeneration != 0 {
				t.Fatal("rejected external start changed the pending session")
			}
			// A local retry can still take over from automatic recovery.
			unavailable := errors.New("no adapter")
			s.runtimeAdapters = func() ([]AdapterView, error) { return nil, unavailable }
			if _, err := s.StartContext(t.Context(), "tun"); !errors.Is(err, unavailable) || s.runtimeBindingRecovery != nil {
				t.Fatal("local retry could not supersede recovery", err)
			}
		})
	}
}

func TestAdapterConsentIgnoresOrderButPinsDeviceBindings(t *testing.T) {
	pool := AdapterView{ID: "a", Name: "WLAN", Selected: true, Operational: true, IfIndex: 2, DNSServers: []string{"1.1.1.1"}}
	dns := AdapterView{ID: "b", Allowed: true, SourceIPv6: "2001:db8::1"}
	pinned := PinAdapterConsent([]AdapterView{pool, dns})
	if !pinned.Matches([]AdapterView{dns, {ID: "unused"}, pool}) {
		t.Fatal("order or unrelated link invalidated consent")
	}
	if pinned.Matches([]AdapterView{pool}) {
		t.Fatal("lost exit was accepted")
	}
	changed := dns
	changed.SourceIPv6 = "2001:db8::2"
	if pinned.Matches([]AdapterView{pool, changed}) {
		t.Fatal("new IPv6 address accepted")
	}
	pool.DNSServers[0] = "192.0.2.2"
	if pinned.Matches([]AdapterView{pool, dns}) {
		t.Fatal("mutable DNS list escaped into consent")
	}
}

func TestDeviceChangeAfterApprovalBlocksExecution(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	cfg := config.New()
	client := engineclient.New()
	defer client.Close()
	link := AdapterView{Selected: true, Operational: true, ID: "first", Name: "wifi", Address: "127.0.0.1", Weight: 1}
	s := &EngineService{settings: cfg, client: client, lifecycleGate: make(chan struct{}, 1), runtimeAdapters: func() ([]AdapterView, error) { return []AdapterView{link}, nil }}
	rev := cfg.Revisions()
	pinned := ApprovedPlan{Revisions: rev, Adapters: PinAdapterConsent([]AdapterView{link})}
	link.IfIndex++
	if err := s.ApplyStrategy(t.Context(), "weighted", pinned); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("strategy", err)
	}
	if _, err := s.StartChecked(t.Context(), "proxy", &pinned); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("start", err)
	}
	if cfg.Revisions() != rev || client.Hello().ProtocolVersion != 0 {
		t.Fatal("rejected command changed state")
	}
}
