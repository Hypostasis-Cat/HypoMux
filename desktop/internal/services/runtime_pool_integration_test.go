package services

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

// Exercise the live Agent and Core pool on loopback only. Simulate OS enumeration
// without activating a TUN, touching routes or changing the system proxy.
func TestSelectedEthernetRejoinsLiveTUNPool(t *testing.T) {
	ensureRuntimeBindingTestCore(t)
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg := config.New()
	s := &EngineService{client: engineclient.New(), settings: cfg, lifecycleGate: make(chan struct{}, 1)}
	defer s.client.Close()
	current, err := cfg.UpdateHomeStrategy("tun", false, []string{"eth", "wlan"}, map[string]int{"eth": 3, "wlan": 1}, "round-robin")
	if err != nil {
		t.Fatal(err)
	}
	eth := AdapterView{ID: "eth", Name: "Ethernet", Address: "127.0.0.2", Kind: "ethernet", Operational: true}
	wifi := AdapterView{ID: "wlan", Name: "WLAN", Address: "127.0.0.1", Kind: "wifi", Operational: true}
	all := []AdapterView{eth, wifi}
	visible := all
	s.runtimeAdapters = func() ([]AdapterView, error) { return cfg.ApplyPreferences(visible), nil }
	plan, err := compileNetwork(current, cfg.ApplyPreferences(all), true, "WLAN", nil)
	if err != nil {
		t.Fatal(err)
	}
	hello, err := s.client.Ensure(ctx)
	if err != nil {
		t.Fatal(err)
	}
	attempt := startAttempt{service: s, network: plan, mode: "tun", settings: current, hello: hello, policy: "auto"}
	payload, err := attempt.payload()
	if err != nil {
		t.Fatal(err)
	}
	var started engineStartResult
	if err := s.client.Request(ctx, "engine.start", payload, &started); err != nil {
		t.Fatal(err)
	}
	s.rememberRuntimeBindingsLocked("tun", plan.bindings, plan.dns.Adapter)
	act := s.runtimeBindingActions()
	act.stop = func(context.Context) error {
		t.Fatal("an unchanged binding must not tear down working channels")
		return context.Canceled
	}
	act.start = func(context.Context, string) error { return context.Canceled }
	poll := func(times int) {
		for range times {
			if err := s.refreshRuntimeBindings(ctx, act); err != nil {
				t.Fatal(err)
			}
		}
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		io.WriteString(w, host)
	}))
	defer origin.Close()
	assertPhase := func(want string) {
		t.Helper()
		v, err := s.Snapshot()
		if err != nil || len(v.LinkRecoveries) != 1 || v.LinkRecoveries[0].Name != eth.Name || v.LinkRecoveries[0].Phase != want {
			t.Fatalf("want Ethernet %s, got %+v (%v)", want, v.LinkRecoveries, err)
		}
	}
	count := func(label, channel string) int {
		t.Helper()
		endpoint := started.Endpoints.Channels[channel]
		if endpoint == "" {
			t.Fatal(channel)
		}
		tr := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "socks5", Host: endpoint}), DisableKeepAlives: true}
		defer tr.CloseIdleConnections()
		client := http.Client{Transport: tr, Timeout: 2 * time.Second}
		counts := map[string]int{}
		for range 8 {
			req, err := http.NewRequestWithContext(ctx, "GET", origin.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || res.StatusCode != 200 {
				t.Fatal(err, res.Status)
			}
			counts[string(body)]++
		}
		if counts[eth.Address]+counts[wifi.Address] != 8 {
			t.Fatal(counts)
		}
		pool := []string{}
		for _, v := range s.runtimePool {
			pool = append(pool, v.ID)
		}
		t.Logf("%s channel=%s selected=%v pool=%v notice=%q Ethernet=%d WLAN=%d", label, channel, cfg.Cached().SelectedAdapterIDs, pool, s.runtimeBindingNotice, counts[eth.Address], counts[wifi.Address])
		return counts[eth.Address]
	}
	if count("initial", "aggregation") != 4 {
		t.Fatal("unexpected baseline")
	}
	visible = []AdapterView{wifi}
	poll(2)
	assertPhase("waiting")
	if count("removed from inventory", "aggregation") != 0 {
		t.Error("offline Ethernet still received connections")
	}
	// An unrelated unconfirmed DNS change must not block the wired link.
	churn := wifi
	churn.DNSServers = []string{"192.0.2.53"}
	visible = []AdapterView{eth, churn}
	poll(1)
	assertPhase("recovering")
	visible = all
	poll(4)
	if count("return without edits", "aggregation") != 4 {
		t.Fatal("failed control")
	}
	assertPhase("restored")
	visible = []AdapterView{wifi}
	poll(2)
	if _, err := s.SaveScheduling("tun", "weighted", cfg.ApplyPreferences(visible)); err != nil {
		t.Fatal(err)
	}
	poll(2)
	visible = all
	poll(5)
	rows := cfg.ApplyPreferences(visible)
	if !rows[0].Selected || !rows[1].Selected {
		t.Fatal(rows)
	}
	if count("individual Ethernet channel", "nic_eth") != 8 {
		t.Fatal("ethernet unavailable")
	}
	assertPhase("recovering")
	hits := count("return after strategy change offline", "aggregation")
	assertPhase("restored")
	if _, err := s.SaveScheduling("tun", "round-robin", rows); err != nil {
		t.Fatal(err)
	}
	if count("reapply both after return", "aggregation") != 4 {
		t.Fatal("failed to restore")
	}
	if hits != 6 {
		t.Error("the returning link did not recover its 3:1 weight")
	}
	visible = nil
	poll(2)
	if len(s.runtimePool) != 0 {
		t.Error("no adapters should be scheduled while all links are down")
	}
	if snapshot, err := s.Snapshot(); err != nil || snapshot.SchedulingState != "suspended" {
		t.Fatalf("Core did not acknowledge pool suspension: %q, %v", snapshot.SchedulingState, err)
	}
	visible = all
	poll(2)
	if count("both back", "aggregation") != 4 {
		t.Error("both links should be back")
	}
	rows = cfg.ApplyPreferences(visible)
	rows[0].Selected = false
	if _, err := s.SaveScheduling("tun", "round-robin", rows); err != nil {
		t.Fatal(err)
	}
	visible = []AdapterView{wifi}
	poll(2)
	visible = all
	poll(2)
	if count("explicit deselection", "aggregation") != 0 {
		t.Error("deselected link was restored")
	}
}

func TestRecoveryRequiresANewFlowOnTheReturningLink(t *testing.T) {
	a := AdapterView{ID: "a", Name: "Ethernet"}
	pool := []AdapterView{a}
	now := time.Now()
	s := &EngineService{runtimeBindings: pool, linkRecoveries: map[string]linkRecovery{"a": {returned: now}}}
	old, fresh := now.Add(-time.Second), now.Add(time.Second)
	report := telemetryResult{Adapters: []adapterTelemetry{
		{Name: a.Name, LastPoolFlowAt: &old},
		{Name: "Wi-Fi", LastPoolFlowAt: &fresh},
	}}
	if notices := s.linkRecoverySnapshotLocked(report, pool); len(notices) != 1 || notices[0].Phase != "recovering" {
		t.Fatalf("old flow or different link confirmed recovery: %+v", notices)
	}
	report.Adapters[0].LastPoolFlowAt = &fresh
	if notices := s.linkRecoverySnapshotLocked(report, pool); len(notices) != 1 || notices[0].Phase != "restored" {
		t.Fatalf("new reply did not confirm recovery: %+v", notices)
	}
}

func TestRuntimePoolProxyTracksDeviceIdentityAndAvailability(t *testing.T) {
	a := AdapterView{ID: "a", Name: "Ethernet", Address: "127.0.0.2", Selected: true, Operational: true, Weight: 1}
	b := AdapterView{ID: "b", Name: "WLAN", Address: "127.0.0.1", Selected: true, Operational: true, Weight: 1}
	visible := []AdapterView{a, b}
	s, ctx, poll := newRuntimeBindingLoopbackService(t, &visible)
	replacement := a
	replacement.ID = "new-device"
	down := a
	down.Operational = false
	leasePending := a
	leasePending.Address = ""
	for _, missing := range []AdapterView{down, replacement, leasePending} {
		visible = []AdapterView{missing, b}
		poll()
		if len(s.runtimePool) != 1 || s.runtimePool[0].ID != "b" {
			t.Fatal("scheduled offline or replacement device", s.runtimePool)
		}
	}
	// A failed scan cannot count as a recovery or erase the remaining link.
	if err := s.applyRuntimeBindings(ctx, s.runtimeBindingActions(), nil, context.DeadlineExceeded); err == nil || len(s.runtimePool) != 1 {
		t.Fatal("scan error modified the pool")
	}
	visible = []AdapterView{a, b}
	poll()
	if len(s.runtimePool) != 2 || len(s.runtimeBindingRestarts) != 0 {
		t.Fatal("proxy did not rejoin in place", s.runtimePool)
	}
	s.cancelRuntimeBindingRefresh()
	visible = []AdapterView{b}
	poll()
	if s.runtimeBindingEnabled || len(s.linkRecoveries) != 0 {
		t.Fatal("automatic recovery survived explicit cancellation")
	}
}
