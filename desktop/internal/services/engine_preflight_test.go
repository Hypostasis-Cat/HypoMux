package services

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

// Use an unavailable broker so a failed assertion can never lead to a real
// takeover. These tests exercise the actual start, stop and rebind paths.
func testPreflightEngine(t *testing.T) *EngineService {
	t.Helper()
	tun := testTunService(t, tunPlatformSnapshot{})
	s := &EngineService{
		client: engineclient.New(), settings: tun.settings, tun: tun,
		lifecycleGate: make(chan struct{}, 1), runtimeAdapters: tun.listAdapters,
	}
	t.Cleanup(s.client.Close)
	return s
}

func TestCancelledLifecycleWaiterCannotAcquireIdleNetwork(t *testing.T) {
	s := testPreflightEngine(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 20 {
		if release, err := s.acquireIdle(ctx); !errors.Is(err, context.Canceled) || release != nil || len(s.lifecycleGate) != 0 {
			t.Fatalf("cancelled waiter acquired or leaked the gate: %v", err)
		}
	}
}

func TestStopInterruptsUnresponsiveInventoryBeforeAnyChange(t *testing.T) {
	for _, operation := range []string{"proxy", "tun", "tun-final", "schedule", "diagnostic", "egress"} {
		t.Run(operation, func(t *testing.T) {
			s := testPreflightEngine(t)
			links, err := s.tun.listAdapters()
			if err != nil || len(links) == 0 {
				t.Fatal("invalid inventory", err)
			}
			entered, unblock, exited := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(unblock) })
			defer release()
			scans := 0
			s.runtimeAdapters = func() ([]AdapterView, error) {
				scans++
				if operation == "tun-final" && scans == 1 {
					return links, nil
				}
				select {
				case <-entered:
					t.Error("duplicated a pending OS scan")
					return nil, errors.New("duplicate scan")
				default:
				}
				close(entered)
				<-unblock // native enumeration has no cancellation API
				close(exited)
				return nil, errors.New("late inventory")
			}
			before := s.settings.Revisions()
			done := make(chan error, 1)
			go func() {
				var err error
				switch operation {
				case "proxy", "tun":
					_, err = s.StartContext(t.Context(), operation)
				case "tun-final":
					_, err = s.StartContext(t.Context(), "tun")
				case "schedule":
					_, err = s.SaveScheduling("proxy", "weighted", links)
				case "diagnostic":
					_, err = s.SaveDiagnosticSelection([]string{links[0].ID})
				case "egress":
					_, err = s.SetEgressAllowed(links[0].ID, true)
				}
				done <- err
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatal("did not reach inventory", err)
			case <-time.After(3 * time.Second):
				t.Fatal("inventory never started")
			}
			stopped := make(chan error, 1)
			go func() {
				_, err := s.Stop()
				stopped <- err
			}()
			for _, ch := range []chan error{stopped, done} {
				select {
				case err := <-ch:
					if (ch == stopped && err != nil) || (ch == done && !errors.Is(err, context.Canceled)) {
						t.Errorf("unexpected result: %v", err)
					}
				case <-time.After(time.Second):
					release()
					t.Error("stop or canceled command waited for the OS")
					<-ch
				}
			}
			if len(s.lifecycleGate) != 0 || s.currentTransition() != "" || s.settings.Revisions() != before {
				t.Fatal("canceled inventory retained the gate, startup or wrote settings")
			}
			for range 3 {
				if _, err := s.SaveScheduling("proxy", "weighted", links); err == nil || !strings.Contains(err.Error(), "上次网卡扫描") {
					t.Fatalf("allowed another scan while the driver was blocked: %v", err)
				}
			}
			release()
			<-exited
		})
	}
}

func TestDelayedDesktopStartDoesNotSubstituteNewPreflightFindings(t *testing.T) {
	s := testPreflightEngine(t)
	now := s.tun.now()
	s.tun.now = func() time.Time { return now }
	s.tun.inspectPlatform = func(context.Context, bool) tunPlatformSnapshot {
		return tunPlatformSnapshot{PrivilegeBrokerAvailable: true, WFPReady: true}
	}
	check, err := s.tun.Preflight(nil)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := s.tun.ConfirmedPlan(check.ConfirmationID)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	calls := 0
	s.tun.inspectPlatform = func(context.Context, bool) tunPlatformSnapshot {
		calls++
		return tunPlatformSnapshot{} // no broker, no possibility of a real takeover
	}
	_, err = s.StartChecked(t.Context(), "tun", expected)
	if !errors.Is(err, config.ErrPlanChanged) || calls != 1 || len(s.lifecycleGate) != 0 || s.runtimeBindingEnabled {
		t.Fatal("changed inspection escaped the confirmation check", calls, err)
	}
	if _, err := s.tun.ConfirmedPlan(check.ConfirmationID); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("consumed inspection remained available", err)
	}
}

func TestTunPreflightReleasesLifecycleAndStopCancelsInspection(t *testing.T) {
	for _, path := range []string{"start", "rebind", "request_cancel", "busy_gate"} {
		t.Run(path, func(t *testing.T) {
			s := testPreflightEngine(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			entered, done := make(chan struct{}), make(chan error, 1)
			s.tun.inspectPlatform = func(check context.Context, _ bool) tunPlatformSnapshot {
				close(entered)
				select {
				case <-check.Done():
				case <-ctx.Done():
				}
				return tunPlatformSnapshot{}
			}
			go func() {
				if path == "rebind" {
					if err := s.acquireLifecycle(ctx); err != nil {
						done <- err
						return
					}
					err := s.runtimeBindingActions().start(ctx, "tun")
					s.releaseLifecycle()
					done <- err
					return
				}
				_, err := s.StartContext(ctx, "tun")
				done <- err
			}()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("did not inspect: %v", err)
			case <-ctx.Done():
				t.Fatal("inspection never started")
			}
			select {
			case s.lifecycleGate <- struct{}{}:
				s.releaseLifecycle()
			default:
				t.Fatal("slow platform inspection owns the lifecycle gate")
			}
			if release, err := s.acquireIdle(ctx); err == nil {
				release()
				t.Fatal("an exclusive idle-only operation overlapped pending startup")
			}
			if path == "busy_gate" {
				s.lifecycleGate <- struct{}{}
				defer s.releaseLifecycle()
				cancel()
			} else if path == "request_cancel" {
				cancel()
			} else {
				if _, err := s.StartContext(ctx, "tun"); err == nil || !strings.Contains(err.Error(), "TUN 启动检查") {
					t.Fatalf("overlapping start admitted: %v", err)
				}
				if snap, err := s.Stop(); err != nil || snap.Phase != "stopped" {
					t.Fatalf("stop failed: %+v %v", snap, err)
				}
			}
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("unexpected cancellation result: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("inspection did not receive cancellation")
			}
			if !s.tun.Latest().CheckedAt.IsZero() || (len(s.lifecycleGate) == 1) != (path == "busy_gate") || s.preflightCancel != nil || s.runtimeBindingEnabled || s.transitionPhase != "" {
				t.Fatal("canceled inspection leaked a result, lease or restart")
			}
		})
	}
}

func TestTunPreflightRechecksInputsAfterReacquiringLifecycle(t *testing.T) {
	for _, change := range []string{"binding", "dns", "policy", "consent", "expired", "language", "cached"} {
		t.Run(change, func(t *testing.T) {
			s := testPreflightEngine(t)
			links, _ := s.tun.listAdapters()
			revision := s.settings.Revisions()
			now := s.tun.now()
			s.tun.now = func() time.Time { return now }
			inspections, scans := 0, 0
			s.tun.inspectPlatform = func(context.Context, bool) tunPlatformSnapshot {
				inspections++
				if len(s.lifecycleGate) != 0 {
					t.Fatal("inspection held the lifecycle gate")
				}
				return tunPlatformSnapshot{}
			}
			if change == "cached" {
				if _, err := s.tun.PreflightContext(t.Context(), nil); err != nil {
					t.Fatal(err)
				}
			}
			s.runtimeAdapters = func() ([]AdapterView, error) {
				scans++
				if scans == 2 {
					if len(s.lifecycleGate) != 1 {
						t.Fatal("final device scan did not own the gate")
					}
					switch change {
					case "binding", "consent":
						links[0].Address = "192.168.10.99"
					case "dns":
						links[0].DNSServers = []string{"192.168.10.1"}
					case "policy":
						if _, err := s.settings.UpdateFields(config.Settings{StrictRoute: false}, []string{"strict_route"}); err != nil {
							t.Fatal(err)
						}
					case "language":
						if _, err := s.settings.UpdateFields(config.Settings{Language: "en"}, []string{"language"}); err != nil {
							t.Fatal(err)
						}
					case "expired":
						now = now.Add(startupPreflightReuseWindow + time.Millisecond)
					}
				}
				return links, nil
			}
			var err error
			if change == "consent" {
				_, err = s.StartChecked(t.Context(), "tun", &ApprovedPlan{Revisions: revision, Adapters: PinAdapterConsent(links)})
			} else {
				_, err = s.StartContext(t.Context(), "tun")
			}
			if err == nil || scans != 2 || inspections != 1 || s.runtimeBindingEnabled || len(s.lifecycleGate) != 0 {
				t.Fatalf("scans=%d inspections=%d error=%v", scans, inspections, err)
			}
			switch change {
			case "policy", "consent":
				if !errors.Is(err, config.ErrPlanChanged) {
					t.Fatal(err)
				}
			case "language", "cached":
				if !strings.Contains(err.Error(), "TUN 预检阻止启动") {
					t.Fatal(err)
				}
			default:
				if !strings.Contains(err.Error(), "预检已过期或网卡绑定发生变化") {
					t.Fatal(err)
				}
			}
		})
	}
}
