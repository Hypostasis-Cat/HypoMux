package services

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

// Exercise the transaction synchronously with the simulated inventory.
func (s *EngineService) refreshRuntimeBindings(ctx context.Context, actions runtimeBindingActions) error {
	inventory, err := s.availableRuntimeAdapters()
	return s.applyRuntimeBindings(ctx, actions, inventory, err)
}

func startTestRuntimeBindingMonitor(t *testing.T, service *EngineService) (tick, stop func()) {
	t.Helper()
	done, exited := make(chan struct{}), make(chan struct{})
	ticks := make(chan time.Time)
	go func() {
		defer close(exited)
		service.runRuntimeBindingMonitor(done, ticks)
	}()
	stop = sync.OnceFunc(func() {
		close(done)
		select {
		case <-exited:
		case <-time.After(time.Second):
			t.Error("backend monitor did not exit")
		}
	})
	t.Cleanup(stop)
	tick = func() {
		t.Helper()
		select {
		case ticks <- time.Now():
		case <-exited:
			t.Fatal("backend monitor exited before the tick")
		case <-time.After(time.Second):
			t.Fatal("backend monitor did not consume the tick")
		}
	}
	return tick, stop
}

func TestRuntimeBindingMonitorCoalescesEventAndAdjacentPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		defer close(done)
		ticks, events := make(chan time.Time), make(chan struct{})
		old := runtimeBindingFixture()
		scans := 0
		s := &EngineService{
			lifecycleGate: make(chan struct{}, 1), runtimeBindingEnabled: true,
			runtimeBindings: []AdapterView{old},
			runtimeAdapters: func() ([]AdapterView, error) {
				scans++
				return []AdapterView{old}, nil
			},
		}
		go s.monitorBindingEvents(done, ticks, events)
		events <- struct{}{}
		time.Sleep(360 * time.Millisecond)
		synctest.Wait()
		if scans != 1 {
			t.Fatalf("expected a prompt event scan, got %d", scans)
		}
		ticks <- time.Now()
		synctest.Wait()
		if scans != 1 {
			t.Fatal("an adjacent poll could confirm the same transient change twice")
		}
		time.Sleep(runtimeBindingPollInterval)
		ticks <- time.Now()
		synctest.Wait()
		if scans != 2 {
			t.Fatal("the next regular poll must still run")
		}
	})
}

func TestRuntimeBindingMonitorScansWithoutSnapshotsAndStopsScanningAfterStop(t *testing.T) {
	old := runtimeBindingFixture()
	var scans atomic.Int64
	scanned := make(chan struct{}, 1)
	service := &EngineService{lifecycleGate: make(chan struct{}, 1), runtimeBindings: []AdapterView{old},
		runtimeBindingEnabled: true, runtimeAdapters: func() ([]AdapterView, error) {
			scans.Add(1)
			scanned <- struct{}{}
			return []AdapterView{old}, nil
		}}
	tick, stop := startTestRuntimeBindingMonitor(t, service)
	tick()
	select {
	case <-scanned:
	case <-time.After(time.Second):
		t.Fatal("backend did not scan without a Snapshot call")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := service.acquireLifecycle(ctx); err != nil {
		t.Fatal(err)
	}
	service.releaseLifecycle()
	service.cancelRuntimeBindingRefresh()
	tick()
	stop()
	if err := service.acquireLifecycle(ctx); err != nil {
		t.Fatal(err)
	}
	service.releaseLifecycle()
	if scans.Load() != 1 {
		t.Fatal("stopped session still scanned adapters", scans.Load())
	}
}

func TestRuntimeBindingMonitorSkipsInactiveAndBusySessions(t *testing.T) {
	for _, scenario := range []string{"stopped", "closing", "no_bindings", "busy"} {
		t.Run(scenario, func(t *testing.T) {
			old := runtimeBindingFixture()
			var scans atomic.Int64
			service := &EngineService{lifecycleGate: make(chan struct{}, 1), runtimeBindings: []AdapterView{old},
				runtimeBindingEnabled: true, runtimeAdapters: func() ([]AdapterView, error) {
					scans.Add(1)
					return []AdapterView{old}, nil
				}}
			switch scenario {
			case "stopped":
				service.runtimeBindingEnabled = false
			case "closing":
				service.closing = true
			case "no_bindings":
				service.runtimeBindings = nil
			case "busy":
				service.lifecycleGate <- struct{}{}
			}
			tick, stop := startTestRuntimeBindingMonitor(t, service)
			tick()
			stop()
			if scenario == "busy" {
				service.releaseLifecycle()
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := service.acquireLifecycle(ctx); err != nil {
				t.Fatal(err)
			}
			service.releaseLifecycle()
			if scans.Load() != 0 {
				t.Fatal("inactive/busy session scanned adapters", scans.Load())
			}
		})
	}
}

func TestRuntimeBindingMonitorExitsWhenClientPermanentlyCloses(t *testing.T) {
	service := &EngineService{client: engineclient.New(), bindingMonitorDone: make(chan struct{})}
	t.Cleanup(service.client.Close)
	go service.watchRuntimeBindings()
	service.client.Close()
	select {
	case <-service.bindingMonitorDone:
	case <-time.After(time.Second):
		t.Fatal("closing the client left the backend monitor running")
	}
}

func runtimeBindingFixture() AdapterView {
	return AdapterView{ID: "wifi", Name: "WLAN", SourceIPv6: "2001:db8::1", IPv6IfIndex: 7,
		DNSServers: []string{"fe80::1%7"}, Operational: true, Selected: true, Weight: 1}
}

// Issue #109: the list returns whenever the TUN stops, so each restart would
// capture it again and lose it again. The session must simply keep running.
func TestRuntimeBindingTUNHiddenDNSDoesNotRestart(t *testing.T) {
	old := runtimeBindingFixture()
	old.DNSServers = []string{"2001:db8::53"}
	next := old.Clone()
	next.DNSServers = nil
	service := &EngineService{settings: config.Open(t.TempDir(), config.Autostart{}),
		runtimeBindings: []AdapterView{old}, runtimeBindingMode: "tun", runtimeBindingEnabled: true,
		runtimeAdapters: func() ([]AdapterView, error) { return []AdapterView{next}, nil }}
	fail := func(context.Context) error { t.Fatal("hidden DNS restarted the session"); return nil }
	err := service.refreshRuntimeBindings(context.Background(), runtimeBindingActions{
		status: func(context.Context) (string, error) { return "running", nil },
		stop:   fail,
		start:  func(ctx context.Context, _ string) error { return fail(ctx) },
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeBindingRestartBudgetHoldsBackALoop(t *testing.T) {
	old := runtimeBindingFixture()
	next := old.Clone()
	next.SourceIPv6 = "2001:db8::2"
	service := &EngineService{settings: config.Open(t.TempDir(), config.Autostart{}),
		runtimeBindings: []AdapterView{old}, runtimeBindingMode: "tun", runtimeBindingEnabled: true,
		runtimeAdapters: func() ([]AdapterView, error) { return []AdapterView{next}, nil }}
	stops, starts := 0, 0
	actions := runtimeBindingActions{
		status: func(context.Context) (string, error) { return "running", nil },
		stop:   func(context.Context) error { stops++; return nil },
		start: func(context.Context, string) error {
			starts++
			// Distinct addresses still share the overall restart budget.
			service.rememberRuntimeBindingsLocked("tun", []AdapterView{old}, AdapterView{})
			return nil
		},
	}
	refresh := func() {
		t.Helper()
		if err := service.refreshRuntimeBindings(context.Background(), actions); err != nil {
			t.Fatal(err)
		}
	}
	for i := range runtimeBindingRestartLimit {
		next.SourceIPv6 = "2001:db8::" + strconv.Itoa(i+2)
		refresh()
	}
	if stops != runtimeBindingRestartLimit || starts != runtimeBindingRestartLimit || service.runtimeBindingNotice != "" {
		t.Fatal("restarts within budget were blocked", stops, starts, service.runtimeBindingNotice)
	}
	next.SourceIPv6 = "2001:db8::99"
	refresh()
	if stops != runtimeBindingRestartLimit || starts != runtimeBindingRestartLimit {
		t.Fatal("restart loop was not held back", stops, starts)
	}
	if !strings.Contains(service.runtimeBindingNotice, "暂停自动重新绑定") || !service.runtimeBindingEnabled {
		t.Fatal("held-back session must stay monitored and tell the user", service.runtimeBindingNotice)
	}

	// The window ages out, so a genuine later change still recovers.
	service.runtimeBindingRestarts[0] = time.Now().Add(-runtimeBindingRestartWindow)
	refresh()
	if stops != runtimeBindingRestartLimit+1 || service.runtimeBindingNotice != "" {
		t.Fatal("aged budget did not allow recovery", stops, service.runtimeBindingNotice)
	}

	// An explicit Start/Stop is the user's own retry and starts a fresh budget.
	service.cancelRuntimeBindingRefresh()
	if service.runtimeBindingRestarts != nil {
		t.Fatal("explicit lifecycle action kept the restart budget")
	}
}

func TestRuntimeBindingRestartBudgetSparesFailedRecoveryRetries(t *testing.T) {
	old := runtimeBindingFixture()
	service := &EngineService{settings: config.Open(t.TempDir(), config.Autostart{}),
		runtimeBindings: []AdapterView{old}, runtimeBindingMode: "tun", runtimeBindingEnabled: true,
		runtimeBindingRecovery: &runtimeBindingRecovery{},
		runtimeAdapters:        func() ([]AdapterView, error) { return []AdapterView{old}, nil }}
	for range runtimeBindingRestartLimit {
		service.allowRuntimeBindingRestart(time.Now())
	}
	starts := 0
	err := service.refreshRuntimeBindings(context.Background(), runtimeBindingActions{
		stop:  func(context.Context) error { return nil },
		start: func(context.Context, string) error { starts++; return nil },
	})
	if err != nil || starts != 1 {
		t.Fatal("a stopped session must keep retrying its recovery", starts, err)
	}
}

func TestRuntimeBindingConflictDefersRestartUntilRequiredExitReturns(t *testing.T) {
	for _, mode := range []string{"tun", "proxy"} {
		t.Run(mode, func(t *testing.T) {
			cfg, links := testLinkPlan()
			cfg.Mode = mode
			cfg.DNSEgressMode, cfg.DNSAdapterID = config.DNSEgressAdapter, links[1].ID
			old := adapters.Clone(links[:2])
			links[0].Address = "192.0.2.35"
			current := links[:1]
			s := &EngineService{
				settings: testProfile(t, cfg), runtimeBindings: old, runtimeBindingMode: mode, runtimeBindingEnabled: true,
				runtimeAdapters: func() ([]AdapterView, error) { return current, nil },
			}
			var stops, starts int
			actions := runtimeBindingActions{
				status: func(context.Context) (string, error) { return "running", nil },
				stop:   func(context.Context) error { stops++; return nil },
				start:  func(context.Context, string) error { starts++; return nil },
			}
			refresh := func() {
				t.Helper()
				if err := s.refreshRuntimeBindings(t.Context(), actions); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "tun" {
				for range runtimeBindingRestartLimit + 1 {
					refresh()
				}
				if stops != 0 || starts != 0 || s.runtimeBindingRecovery != nil || len(s.runtimeBindingRestarts) > 0 {
					t.Fatal("tore down a live TUN or spent its restart budget despite missing pinned egress", stops, starts)
				}
				if !strings.Contains(s.runtimeBindingNotice, "DNS") || !strings.Contains(s.runtimeBindingNotice, "全局默认规则") {
					t.Fatal("missing dependencies were not explained", s.runtimeBindingNotice)
				}
				current = links
			}
			refresh()
			if stops != 1 || starts != 1 || s.runtimeBindingNotice != "" {
				t.Fatal("ready session did not recover", stops, starts, s.runtimeBindingNotice)
			}
		})
	}
}

func TestRuntimeBindingRecoveryGatesCleanupStartupAndOwnedHotspot(t *testing.T) {
	for _, scenario := range []string{"changed", "unchanged", "missing", "scan_error", "stopped", "status_error", "stop_error", "start_error", "cancel_after_stop", "hotspot", "hotspot_error"} {
		t.Run(scenario, func(t *testing.T) {
			old := runtimeBindingFixture()
			next := old.Clone()
			next.SourceIPv6 = "2001:db8::2"
			service := &EngineService{settings: config.Open(t.TempDir(), config.Autostart{}),
				runtimeBindings: []AdapterView{old}, runtimeBindingMode: "tun", runtimeBindingEnabled: true}
			service.runtimeAdapters = func() ([]AdapterView, error) {
				if scenario == "scan_error" {
					return nil, errors.New("inspection incomplete")
				}
				if scenario == "missing" {
					return nil, nil
				}
				if scenario == "unchanged" {
					return []AdapterView{old}, nil
				}
				return []AdapterView{next}, nil
			}
			hotspot := HotspotConfig{SSID: "owned", Password: "owned-secret", Band: "auto"}
			if strings.HasPrefix(scenario, "hotspot") {
				service.hotspot = &hotspotSession{config: hotspot, status: HotspotStatus{State: "running"}}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls []string
			err := service.refreshRuntimeBindings(ctx, runtimeBindingActions{
				status: func(context.Context) (string, error) {
					calls = append(calls, "status")
					if scenario == "stopped" {
						return "stopped", nil
					}
					if scenario == "status_error" {
						return "", errors.New("Core unavailable")
					}
					return "running", nil
				},
				stop: func(context.Context) error {
					calls = append(calls, "stop")
					if scenario == "stop_error" {
						return errors.New("cleanup failed")
					}
					if scenario == "cancel_after_stop" {
						cancel()
					}
					return nil
				},
				start: func(_ context.Context, mode string) error {
					if mode != "tun" {
						t.Fatal("recovery changed the active mode", mode)
					}
					calls = append(calls, "start")
					if scenario == "start_error" {
						return errors.New("new address disappeared")
					}
					return nil
				},
				hotspot: func(_ context.Context, got HotspotConfig) error {
					if got != hotspot {
						t.Fatal("recovery changed the owned hotspot")
					}
					calls = append(calls, "hotspot")
					if scenario == "hotspot_error" {
						return errors.New("sharing unavailable")
					}
					return nil
				},
			})
			want := []string{"status", "stop", "start"}
			wantErr := false
			switch scenario {
			case "unchanged", "missing":
				want = nil
			case "scan_error":
				want, wantErr = nil, true
			case "stopped":
				want = []string{"status"}
			case "status_error":
				want, wantErr = []string{"status"}, true
			case "stop_error", "cancel_after_stop":
				want, wantErr = []string{"status", "stop"}, true
			case "start_error":
				wantErr = true
			case "hotspot", "hotspot_error":
				want = append(want, "hotspot")
				wantErr = scenario == "hotspot_error"
			}
			if !reflect.DeepEqual(calls, want) || (err != nil) != wantErr {
				t.Fatal(calls, want, err)
			}
			if scenario == "missing" && !strings.Contains(service.runtimeBindingNotice, "等待网卡") {
				t.Fatal("missing interface was not reported")
			}
			if scenario == "cancel_after_stop" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

func TestRuntimeBindingStopCancelsScanAndPreventsLateRestart(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	releaseScan := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseScan)
	var scans atomic.Int64
	old := runtimeBindingFixture()
	service := &EngineService{lifecycleGate: make(chan struct{}, 1), runtimeBindings: []AdapterView{old},
		runtimeBindingMode: "proxy", runtimeBindingEnabled: true}
	service.runtimeAdapters = func() ([]AdapterView, error) {
		scans.Add(1)
		close(entered)
		<-release
		next := old
		next.SourceIPv6 = "2001:db8::2"
		return []AdapterView{next}, nil
	}
	tick, stop := startTestRuntimeBindingMonitor(t, service)
	tick()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("background scan did not start")
	}
	tick()
	service.cancelRuntimeBindingRefresh()
	// Stop must be able to release listeners even while the Windows inventory
	// call is stalled. The returning scan cannot act on its old generation.
	select {
	case service.lifecycleGate <- struct{}{}:
		service.releaseLifecycle()
	default:
		t.Fatal("pending adapter scan blocked Stop")
	}
	releaseScan()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := service.acquireLifecycle(ctx); err != nil {
		t.Fatal("recovery retained lifecycle ownership after Stop", err)
	}
	service.releaseLifecycle()
	tick()
	stop()
	service.mu.Lock()
	enabled, refreshing, notice := service.runtimeBindingEnabled, service.runtimeBindingRefresh, service.runtimeBindingNotice
	service.mu.Unlock()
	if scans.Load() != 1 || enabled || refreshing || notice != "" {
		t.Fatal("late recovery survived explicit Stop", scans.Load(), enabled, refreshing, notice)
	}
}

func TestRuntimeBindingPoolUpdateRetainsOldExplicitBindingAndCopiesDNS(t *testing.T) {
	old := runtimeBindingFixture()
	service := &EngineService{}
	service.rememberRuntimeBindingsLocked("tun", []AdapterView{old}, AdapterView{})
	next, added := old, old
	next.SourceIPv6 = "2001:db8::2"
	added.ID, added.Name = "new", "new"
	service.rememberAdditionalRuntimeBindings([]AdapterView{next, added})
	added.DNSServers[0] = "2001:db8::99"
	if len(service.runtimeBindings) != 2 || service.runtimeBindings[0].SourceIPv6 != "2001:db8::1" || service.runtimeBindings[1].DNSServers[0] != "fe80::1%7" {
		t.Fatal("pool update hid a stale explicit channel or aliased DNS metadata", service.runtimeBindings)
	}
}

func TestRuntimeBindingRetryWaitsForAddressAndPreservesHotspot(t *testing.T) {
	old := runtimeBindingFixture()
	next := old
	next.SourceIPv6 = "2001:db8::2"
	available := []AdapterView{next}
	hotspot := HotspotConfig{SSID: "owned", Password: "owned-secret", Band: "auto"}
	s := &EngineService{settings: config.Open(t.TempDir(), config.Autostart{}),
		runtimeBindings: []AdapterView{old}, runtimeBindingMode: "tun", runtimeBindingEnabled: true,
		hotspot:         &hotspotSession{config: hotspot, status: HotspotStatus{State: "running"}},
		runtimeAdapters: func() ([]AdapterView, error) { return available, nil }}
	starts, stops, restores := 0, 0, 0
	actions := runtimeBindingActions{
		status: func(context.Context) (string, error) { return "running", nil },
		stop:   func(context.Context) error { stops++; s.hotspot = nil; return nil },
		start: func(context.Context, string) error {
			starts++
			if starts == 1 {
				return errors.New("temporary failure")
			}
			s.rememberRuntimeBindingsLocked("tun", available, AdapterView{})
			return nil
		},
		hotspot: func(_ context.Context, got HotspotConfig) error {
			restores++
			if got != hotspot {
				t.Fatal("lost original hotspot configuration")
			}
			return nil
		},
	}
	if err := s.refreshRuntimeBindings(context.Background(), actions); err == nil {
		t.Fatal("expected startup failure")
	}
	available = nil
	if err := s.refreshRuntimeBindings(context.Background(), actions); err != nil {
		t.Fatal(err)
	}
	if starts != 1 || stops != 1 || restores != 0 {
		t.Fatal("attempted recovery before an address returned")
	}
	available = []AdapterView{old} // Restoring the old address must also retry.
	if err := s.refreshRuntimeBindings(context.Background(), actions); err != nil {
		t.Fatal(err)
	}
	if starts != 2 || stops != 2 || restores != 1 || s.runtimeBindingRecovery != nil {
		t.Fatal("recovery intent was lost or not retired")
	}
}

func TestRuntimeBindingStopDuringRestartPreventsHotspotRelaunch(t *testing.T) {
	old := runtimeBindingFixture()
	next := old
	next.SourceIPv6 = "2001:db8::2"
	s := &EngineService{settings: config.Open(t.TempDir(), config.Autostart{}),
		runtimeBindings: []AdapterView{old}, runtimeBindingMode: "tun", runtimeBindingEnabled: true,
		hotspot:         &hotspotSession{status: HotspotStatus{State: "running"}},
		runtimeAdapters: func() ([]AdapterView, error) { return []AdapterView{next}, nil }}
	var finish func()
	err := s.refreshRuntimeBindings(t.Context(), runtimeBindingActions{
		status: func(context.Context) (string, error) { return "running", nil },
		stop:   func(context.Context) error { return nil },
		start: func(context.Context, string) error {
			finish = s.hotspotLifecycle.BeginStop()
			return nil
		},
		hotspot: func(context.Context, HotspotConfig) error {
			t.Fatal("stop was overtaken by a hotspot restart")
			return nil
		},
	})
	if err != nil || finish == nil {
		t.Fatal("aggregation should have recovered", err)
	}
	finish()
}

func TestRuntimeBindingStopHotspotRevokesPendingHotspotRestore(t *testing.T) {
	hotspot := HotspotConfig{SSID: "owned", Password: "owned-secret", Band: "auto"}
	s := &EngineService{lifecycleGate: make(chan struct{}, 1), runtimeBindingRecovery: &runtimeBindingRecovery{hotspot: &hotspot}}
	if _, err := s.StopHotspot(); err != nil {
		t.Fatal(err)
	}
	if s.runtimeBindingRecovery == nil || s.runtimeBindingRecovery.hotspot != nil {
		t.Fatal("StopHotspot must revoke only the pending hotspot restore")
	}
}
