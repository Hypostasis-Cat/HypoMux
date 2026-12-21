package services

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

// Simulate a phone hotspot and Ethernet while the service runs. Each call
// supplies one monitor sample, with no UI or real system network changes.
type bindingReplay struct {
	service       *EngineService
	actions       runtimeBindingActions
	wifi          AdapterView
	starts, stops int
}

func replayHotspot(t *testing.T) *bindingReplay {
	t.Helper()
	wifi := runtimeBindingFixture()
	wifi.Address, wifi.IfIndex = "192.0.2.1", 7
	wired := AdapterView{ID: "eth", Name: "Ethernet", Address: "192.0.2.2", IfIndex: 8, Operational: true, Selected: true, Weight: 1}
	r := &bindingReplay{wifi: wifi.Clone()}
	s := &EngineService{settings: config.Open(t.TempDir(), config.Autostart{})}
	s.rememberRuntimeBindingsLocked("tun", []AdapterView{wired, wifi}, AdapterView{})
	s.runtimeAdapters = func() ([]AdapterView, error) { return []AdapterView{r.wifi.Clone(), wired}, nil }
	r.service = s
	r.actions = runtimeBindingActions{
		status: func(context.Context) (string, error) { return "running", nil },
		stop:   func(context.Context) error { r.stops++; return nil },
		start: func(context.Context, string) error {
			r.starts++
			available, _ := s.runtimeAdapters()
			s.rememberRuntimeBindingsLocked("tun", available, AdapterView{})
			return nil
		},
	}
	return r
}

func (r *bindingReplay) poll(t *testing.T) {
	t.Helper()
	if err := r.service.refreshRuntimeBindings(t.Context(), r.actions); err != nil {
		t.Fatal(err)
	}
}

// An unrelated DNS change on the same or another interface must not keep a
// confirmed address replacement waiting for a globally identical scan.
func TestBindingReviewDoesNotStarveStableChangeDuringDNSChurn(t *testing.T) {
	for _, sameDevice := range []bool{true, false} {
		r := replayHotspot(t)
		scan := r.service.runtimeAdapters
		n := 0
		r.service.runtimeAdapters = func() ([]AdapterView, error) {
			inventory, _ := scan()
			row := 1
			if sameDevice {
				row = 0
			}
			n++
			inventory[row].DNSServers = []string{"192.0.2." + strconv.Itoa(50+n%2)}
			return inventory, nil
		}
		r.wifi.SourceIPv6 = "2001:db8::3"
		r.poll(t)
		if r.starts != 0 {
			t.Fatal("acted on first sample")
		}
		r.poll(t)
		if r.starts != 1 || r.service.runtimeBindings[0].SourceIPv6 != r.wifi.SourceIPv6 {
			t.Fatalf("stable IPv6 address starved during DNS churn on same device=%t", sameDevice)
		}
		for range 12 {
			r.poll(t)
		}
		if r.starts != 1 {
			t.Fatal("remaining DNS churn triggered another restart")
		}
	}
}

func TestRuntimeBindingHotspotTransientDoesNotStopHealthyPool(t *testing.T) {
	for _, scenario := range []string{"lost_ipv6", "new_ipv6", "dns_swap", "dns_rotate", "ipv6_index", "lost_ipv4"} {
		t.Run(scenario, func(t *testing.T) {
			r := replayHotspot(t)
			stable := r.wifi.Clone()
			if scenario == "dns_rotate" {
				r.wifi.DNSServers = []string{"2001:db8::1", "2001:db8::2"}
				stable = r.wifi.Clone()
				r.service.runtimeBindings[1] = stable.Clone()
			}
			for range 12 {
				switch scenario {
				case "lost_ipv6":
					r.wifi.SourceIPv6 = ""
				case "new_ipv6":
					r.wifi.SourceIPv6 = "2001:db8::4"
				case "lost_ipv4":
					r.wifi.Address = ""
				case "ipv6_index":
					r.wifi.IPv6IfIndex = 12
				case "dns_swap":
					r.wifi.DNSServers = []string{"2001:db8::53"}
				case "dns_rotate":
					r.wifi.DNSServers = []string{"2001:db8::2", "2001:db8::1"}
				}
				r.poll(t)
				r.wifi = stable.Clone()
				r.poll(t)
			}
			if r.stops != 0 || r.starts != 0 || len(r.service.runtimeBindingRestarts) != 0 {
				t.Fatalf("single-sample change disconnected a working pool: stops=%d starts=%d", r.stops, r.starts)
			}
		})
	}
}

func TestRuntimeBindingHotspotDifferentTargetsNeedIndependentEvidence(t *testing.T) {
	r := replayHotspot(t)
	for _, v := range []string{"2001:db8::3", "2001:db8::4", "2001:db8::5"} {
		r.wifi.SourceIPv6 = v
		r.poll(t)
	}
	if r.starts != 0 {
		t.Fatal("different addresses were mistaken for repeat observations", r.starts)
	}
	r.wifi.Metric++
	r.poll(t)
	if r.starts != 1 || r.stops != 1 {
		t.Fatal("stable replacement not applied", r.starts, r.stops)
	}
	for range 5 {
		r.poll(t)
	}
	if r.starts != 1 {
		t.Fatal("churn after adoption", r.starts)
	}
}

func TestRuntimeBindingHotspotRestartRecapturesOriginalBinding(t *testing.T) {
	r := replayHotspot(t)
	preTUN := r.wifi.Clone()
	// DNS is different only while the TUN is up. Restarting never adopts
	// the observed DNS value because it disappears during teardown.
	r.wifi.DNSServers = []string{"2001:db8::53"}
	start := r.actions.start
	r.actions.start = func(ctx context.Context, mode string) error {
		active := r.wifi.Clone()
		r.wifi = preTUN
		err := start(ctx, mode)
		r.wifi = active
		return err
	}
	for range 25 {
		r.poll(t)
	}
	if r.starts != 1 || r.stops != 1 || len(r.service.runtimeBindingRestarts) != 1 || r.service.runtimeBindingNotice == "" {
		t.Fatal("kept restarting on an unapplied change", r.starts, r.stops, r.service.runtimeBindingNotice)
	}
	r.actions.start = start
	r.wifi.DNSServers = []string{"2001:db8::54"}
	r.poll(t)
	r.poll(t)
	if r.starts != 2 || r.service.runtimeBindingNotice != "" {
		t.Fatal("a different DNS target was not allowed to recover", r.starts, r.service.runtimeBindingNotice)
	}
}

// The restart adopts the new v6 address. Windows still presents a different
// DNS only while the tunnel is up, so that discrepancy must not cause another
// restart or prevent the next real address change from taking effect.
func TestBindingReviewPartialAdoptionKeepsNewEventsIndependent(t *testing.T) {
	r := replayHotspot(t)
	preTUN := r.wifi.Clone()
	start := r.actions.start
	r.actions.start = func(ctx context.Context, mode string) error {
		active := r.wifi.Clone()
		r.wifi.DNSServers = preTUN.DNSServers
		err := start(ctx, mode)
		r.wifi = active
		return err
	}
	r.wifi.SourceIPv6 = "2001:db8::3"
	r.wifi.DNSServers = []string{"2001:db8::53"}
	for range 24 {
		r.poll(t)
	}
	if r.starts != 1 || r.service.runtimeBindingNotice == "" {
		t.Fatalf("partly applied changes triggered %d starts", r.starts)
	}
	for _, v := range []string{"2001:db8::4", "2001:db8::5", "2001:db8::6"} {
		r.wifi.SourceIPv6 = v
		r.poll(t)
	}
	if r.starts != 1 {
		t.Fatal("held DNS changes confirmed a noisy address")
	}
	r.poll(t)
	for range 24 {
		r.poll(t)
	}
	if r.starts != 2 || r.service.runtimeBindings[0].SourceIPv6 != r.wifi.SourceIPv6 {
		t.Fatalf("expected one more restart for a stable address, got %d total", r.starts)
	}
}

func TestRuntimeBindingHotspotFailedRestartBacksOff(t *testing.T) {
	r := replayHotspot(t)
	r.wifi.Address, r.wifi.SourceIPv6 = "192.0.2.30", "2001:db8::8"
	r.actions.start = func(context.Context, string) error { r.starts++; return errors.New("temporary startup failure") }
	for range 20 {
		if err := r.service.refreshRuntimeBindings(t.Context(), r.actions); err != nil && !strings.Contains(err.Error(), "temporary startup failure") {
			t.Fatal(err)
		}
	}
	if r.starts != 2 || r.stops != 2 || r.service.runtimeBindingRecovery == nil {
		t.Fatal("busy recovery loop", r.starts, r.stops)
	}
	r.service.cancelRuntimeBindingRefresh()
	r.poll(t)
	if r.starts != 2 || r.service.runtimeBindingRecovery != nil {
		t.Fatal("explicit stop did not revoke retry")
	}
}

func TestBindingReviewKeepsSuppressionOnlyWhileChangePersists(t *testing.T) {
	old := runtimeBindingFixture()
	old.Address = "192.0.2.1"
	current := old.Clone()
	current.SourceIPv6 = "2001:db8::5"
	diff := func() adapters.BindingDelta {
		d, err := adapters.DiffBindings([]AdapterView{old}, []AdapterView{current})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	stable := diff()
	var review bindingReview
	decision := func(delta adapters.BindingDelta, at time.Time) bindingDecision {
		d, _ := review.observe(delta, at)
		return d
	}
	now := time.Unix(10, 0)
	review.restarted(stable, stable, now)
	// Eight hours of identical TUN-only observations must not cause a
	// periodic restart whenever the ten-minute global budget replenishes.
	for range 8 * time.Hour / runtimeBindingPollInterval {
		now = now.Add(runtimeBindingPollInterval)
		if decision(stable, now) != bindingRepeated {
			t.Fatal("suppression expired while change persisted")
		}
	}
	now = now.Add(runtimeBindingRestartWindow)
	if decision(stable, now) != bindingConfirm || decision(stable, now.Add(runtimeBindingPollInterval)) != bindingReady {
		t.Fatal("a genuine later change could not recover")
	}
	current.Address = "192.0.2.2"
	urgent := diff()
	review.restarted(urgent, urgent, now)
	if decision(urgent, now) != bindingRepeated || decision(urgent, now.Add(runtimeBindingRestartWindow)) != bindingReady {
		t.Fatal("loss of every current source must get a bounded retry")
	}
}

func TestBindingReviewRecoveryStateIsCancellableAndDoesNotHideCleanup(t *testing.T) {
	r := replayHotspot(t)
	s := r.service
	s.client = engineclient.New()
	t.Cleanup(s.client.Close)
	assertPhase := func(want string) {
		t.Helper()
		snap, err := s.Snapshot()
		if err != nil || snap.Phase != "starting" || snap.BindingRefresh != want || snap.Stale || snap.CleanupPending {
			t.Fatal(snap, err)
		}
		tray, err := s.TrayStatus()
		if err != nil || tray.Phase != "starting" {
			t.Fatal(tray, err)
		}
	}
	r.wifi.SourceIPv6 = ""
	r.actions.stop = func(context.Context) error {
		s.transitionPhase = "stopping"
		assertPhase("ipv6")
		s.transitionPhase = ""
		return nil
	}
	r.actions.start = func(context.Context, string) error { return errors.New("retry") }
	r.poll(t)
	if err := s.refreshRuntimeBindings(t.Context(), r.actions); err == nil {
		t.Fatal("expected retry")
	}
	assertPhase("retry")
	// The original binding may reappear while a previously failed restart
	// is in progress. The retry still belongs to the IPv6 loss.
	r.wifi.SourceIPv6 = runtimeBindingFixture().SourceIPv6
	if err := s.refreshRuntimeBindings(t.Context(), r.actions); err == nil {
		t.Fatal("expected a second failed start")
	}
	rec := s.runtimeBindingRecovery
	if rec == nil || rec.cause != "ipv6" || len(rec.changes) != 1 || rec.changes[0].Field != "ipv6" || rec.changes[0].After != "empty" {
		t.Fatal("retry lost the first trigger")
	}
	rec.retryAt = time.Time{}
	s.runtimeAdapters = func() ([]AdapterView, error) { return nil, nil }
	r.poll(t)
	assertPhase("waiting")
	s.recovery.pending = "cleanup"
	if snap, err := s.Snapshot(); err != nil || !snap.CleanupPending || snap.BindingRefresh != "" || snap.Phase != "failed" {
		t.Fatal(snap, err)
	}
	s.recovery.pending = ""
	s.cancelRuntimeBindingRefresh()
	if snap, err := s.Snapshot(); err != nil || snap.Phase != "stopped" || snap.BindingRefresh != "" {
		t.Fatal(snap, err)
	}
}

func TestBindingReviewFailedRetriesRemainBounded(t *testing.T) {
	r := runtimeBindingRecovery{}
	now := time.Unix(10, 0)
	for _, seconds := range []int{0, 10, 20, 40, 60, 60, 60} {
		r.failedAt(now)
		if seconds == 0 && !r.retryAt.IsZero() || seconds != 0 && r.retryAt.Sub(now) != time.Duration(seconds)*time.Second {
			t.Fatal(seconds, r.retryAt)
		}
		now = now.Add(time.Minute)
	}
}

func TestBindingReviewScanErrorClearsUnconfirmedChange(t *testing.T) {
	r := replayHotspot(t)
	r.wifi.DNSServers = []string{"2001:db8::53"}
	r.poll(t)
	scan := r.service.runtimeAdapters
	r.service.runtimeAdapters = func() ([]AdapterView, error) { return nil, errors.New("scan") }
	if err := r.service.refreshRuntimeBindings(t.Context(), r.actions); err == nil {
		t.Fatal("expected scan failure")
	}
	r.service.runtimeAdapters = scan
	r.poll(t)
	if r.stops != 0 {
		t.Fatal("non-consecutive scans confirmed a restart")
	}
	r.poll(t)
	if r.stops != 1 {
		t.Fatal("stable DNS replacement blocked")
	}
}
