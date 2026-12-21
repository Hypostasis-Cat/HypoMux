package services

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

// Ten synthetic device identities, a real Core and real TCP connections. All
// listeners and source bindings are loopback. No Windows interface is changed.
func TestTenAdapterLiveScheduling(t *testing.T) {
	ensureRuntimeBindingTestCore(t)
	var devices []AdapterView
	for n := 1; n <= 10; n++ {
		devices = append(devices, AdapterView{
			ID: fmt.Sprintf("device-%d", n), Name: fmt.Sprintf("Ethernet %d", n),
			Address: fmt.Sprintf("127.0.0.%d", n), Operational: true, Selected: n <= 2, Weight: 1,
		})
	}
	service, ctx := startLoopbackProxy(t, &devices)
	checkReload := func(want []AdapterView) {
		t.Helper()
		persisted := config.New()
		if err := persisted.StartupError(); err != nil {
			t.Fatal(err)
		}
		// Re-enumeration order may change after a USB rescan or UI reconnect.
		inventory := slices.Clone(devices)
		slices.Reverse(inventory)
		for i, got := range persisted.ApplyPreferences(inventory) {
			expected := want[len(want)-1-i]
			if got.ID != expected.ID || got.Selected != expected.Selected || got.Weight != expected.Weight || got.Allowed != expected.Allowed {
				t.Fatalf("reloaded adapter diverged: got %+v, want %+v", got, expected)
			}
		}
	}
	before, err := service.Snapshot()
	if err != nil || before.ActiveProxy == nil || before.ActiveProxy.SystemProxyTakeover || len(before.Adapters) != 2 {
		t.Fatalf("unexpected initial proxy: %+v, %v", before, err)
	}
	endpoint := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(before.ActiveProxy.HTTPPort))}
	transport := &http.Transport{Proxy: http.ProxyURL(endpoint), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: 3 * time.Second}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		source, _, _ := net.SplitHostPort(r.RemoteAddr)
		_, _ = io.WriteString(w, source)
	}))
	defer origin.Close()
	checkPool := func(want []AdapterView) {
		t.Helper()
		seen := map[string]int{}
		for range want {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(res.Body)
			_ = res.Body.Close()
			if err != nil || res.StatusCode != http.StatusOK {
				t.Fatal(res.Status, string(body), err)
			}
			seen[string(body)]++
		}
		for _, device := range want {
			if seen[device.Address] != 1 {
				t.Fatalf("round-robin missed %s: %v", device.ID, seen)
			}
		}
	}
	edit := slices.Clone(devices)
	for i := range edit {
		edit[i].Selected = true
	}
	// The UI is allowed to propose membership and weights, never new addresses.
	edit[4].Address = "192.0.2.5"
	all, err := service.SaveScheduling("proxy", "round-robin", edit)
	if err != nil || len(all) != 10 {
		t.Fatal(len(all), err)
	}
	for i, device := range all {
		if !device.Selected || !device.Allowed || device.ID != devices[i].ID || device.Address != devices[i].Address {
			t.Fatal(device)
		}
	}
	checkReload(all)
	checkPool(all)
	// A strategy-only request must not re-enumerate membership into a new
	// order. Simulate a reversed inventory using the last committed pool.
	beforeIDs := service.settings.Cached().SelectedAdapterIDs
	for _, strategy := range []string{"weighted", "round-robin"} {
		inventory, err := service.availableRuntimeAdapters()
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(inventory)
		approved := ApprovedPlan{Revisions: service.settings.Revisions(), Adapters: PinAdapterConsent(inventory)}
		if err := service.ApplyStrategy(ctx, strategy, approved); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(beforeIDs, service.settings.Cached().SelectedAdapterIDs) {
			t.Fatal("strategy update reordered the pool")
		}
		checkPool(all)
	}
	ten, err := service.Snapshot()
	if err != nil || len(ten.Adapters) != 10 || !ten.StartedAt.Equal(before.StartedAt) || ten.SessionBytes <= before.SessionBytes {
		t.Fatalf("missing live traffic or restarted proxy: %+v, %v", ten, err)
	}
	byID := map[string]AdapterRuntime{}
	for _, a := range ten.Adapters {
		byID[a.ID] = a
	}
	for _, d := range devices {
		if a := byID[d.ID]; a.BytesUp == 0 || a.BytesDown == 0 {
			t.Fatalf("missing traffic for %s: %+v", d.ID, a)
		}
	}
	all[4].Selected = false
	nine, err := service.SaveScheduling("proxy", "round-robin", all)
	if err != nil || len(nine) != 10 || nine[4].Selected || !nine[4].Allowed {
		t.Fatal(nine, err)
	}
	checkPool(slices.Delete(slices.Clone(nine), 4, 5))
	// A USB uplink leaving the pool still owns its historic counters, but
	// address churn on that link must not tear down the other nine streams.
	rescan := func(address string) {
		t.Helper()
		if err := service.acquireLifecycle(ctx); err != nil {
			t.Fatal(err)
		}
		defer service.releaseLifecycle()
		devices[4].Address = address
		for range 3 {
			if err := service.refreshRuntimeBindings(ctx, service.runtimeBindingActions()); err != nil {
				t.Fatal(err)
			}
		}
		if len(service.runtimeBindingRestarts) != 0 || service.runtimeBindingNotice != "" {
			t.Fatal("an inactive or already-updated proxy binding triggered a restart", service.runtimeBindingRestarts, service.runtimeBindingNotice)
		}
	}
	rescan("127.0.0.55")
	checkPool(slices.Delete(slices.Clone(nine), 4, 5))
	// A USB adapter can be replaced while outside the pool. The old name
	// still belongs to its running channels and cumulative counters.
	setDeviceID := func(id string) {
		t.Helper()
		if err := service.acquireLifecycle(ctx); err != nil {
			t.Fatal(err)
		}
		devices[4].ID = id
		service.releaseLifecycle()
	}
	replaced := slices.Clone(nine)
	replaced[4].ID, replaced[4].Selected = "replacement", true
	setDeviceID(replaced[4].ID)
	if _, err := service.SaveScheduling("proxy", "round-robin", replaced); err == nil {
		t.Fatal("new device inherited another device's live name")
	}
	setDeviceID(nine[4].ID)
	checkReload(nine)
	checkPool(slices.Delete(slices.Clone(nine), 4, 5))
	for i := range nine {
		nine[i].Selected = false
	}
	if _, err := service.SaveScheduling("proxy", "round-robin", nine); err == nil {
		t.Fatal("removed every live member")
	}
	if len(service.settings.Cached().SelectedAdapterIDs) != 9 {
		t.Fatal("rejected edit was persisted")
	}
	for i := range nine {
		nine[i].Selected = true
		nine[i].Weight = i + 1
	}
	restored, err := service.SaveScheduling("proxy", "weighted", nine)
	if err != nil || len(restored) != 10 || restored[9].Weight != 10 {
		t.Fatal(restored, err)
	}
	checkReload(restored)
	rescan(devices[4].Address)
	after, err := service.Snapshot()
	if err != nil || !after.Weighted || len(after.Adapters) != 10 || after.ActiveProxy == nil || *after.ActiveProxy != *before.ActiveProxy || !after.StartedAt.Equal(before.StartedAt) {
		t.Fatalf("weighted update changed the session: %+v, %v", after, err)
	}
}
