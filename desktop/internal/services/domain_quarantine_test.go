package services

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type recordedEngineRequests struct {
	methods []string
	params  []map[string]any
	err     error
}

func (r *recordedEngineRequests) request(_ context.Context, method string, params any, _ any) error {
	r.methods = append(r.methods, method)
	r.params = append(r.params, params.(map[string]any))
	return r.err
}

func quarantineTelemetry(expiry *bool, expiresAt time.Time, domains ...string) telemetryResult {
	var telemetry telemetryResult
	for _, domain := range domains {
		telemetry.DomainQuarantines = append(telemetry.DomainQuarantines, BlockedDomainEntry{Adapter: "WLAN", Domain: domain, ExpiresAt: expiresAt})
	}
	telemetry.DomainIsolationExpiry = expiry
	return telemetry
}

func BenchmarkSteadyDomainMaintenance(b *testing.B) {
	for _, count := range []int{0, 1000} {
		b.Run(fmt.Sprintf("%d", count), func(b *testing.B) {
			expiry := true
			records := newBlockedDomainTestService(b, expiry)
			domains := make([]string, count)
			for i := range domains {
				domains[i] = fmt.Sprintf("cdn-%04d.example.test", i)
			}
			sample := quarantineTelemetry(&expiry, records.now().Add(10*time.Minute), domains...)
			sample.Adapters = []adapterTelemetry{{Name: "WLAN"}}
			token := records.runtimeSampleToken()
			syncDomainQuarantines(b.Context(), nil, records, nil, expiry, token, sample)
			if got := len(records.entries["WLAN"]); got != count {
				b.Fatalf("expected %d records, got %d", count, got)
			}
			b.ReportAllocs()
			for b.Loop() {
				syncDomainQuarantines(b.Context(), nil, records, nil, expiry, token, sample)
			}
		})
	}
}

func TestSyncDomainQuarantinesPushesChangedPolicyAndSkipsSample(t *testing.T) {
	service := newBlockedDomainTestService(t, false)
	expiresAt := service.now().Add(30 * time.Minute)
	reported := true
	requests := &recordedEngineRequests{}
	capabilities := []string{domainQuarantineUpdateMethod}

	syncDomainQuarantines(context.Background(), requests.request, service, capabilities, false,
		service.runtimeSampleToken(), quarantineTelemetry(&reported, expiresAt, "a.example.com"))
	if len(requests.methods) != 1 || requests.methods[0] != domainQuarantineUpdateMethod ||
		requests.params[0]["expiry"] != false {
		t.Fatalf("requests = %#v", requests)
	}
	requireBlockedDomainRecords(t, service, nil)

	// Once the engine reports the desktop's policy, samples apply without a request.
	reported = false
	syncDomainQuarantines(context.Background(), requests.request, service, capabilities, false,
		service.runtimeSampleToken(), quarantineTelemetry(&reported, expiresAt, "a.example.com"))
	if len(requests.methods) != 1 {
		t.Fatalf("unexpected extra request: %#v", requests)
	}
	requireBlockedDomainRecords(t, service, map[string]time.Time{"WLAN/a.example.com": expiresAt})
}

func TestSyncDomainQuarantinesHandlesEngineWithoutLivePolicy(t *testing.T) {
	service := newBlockedDomainTestService(t, false)
	expiresAt := service.now().Add(30 * time.Minute)
	requests := &recordedEngineRequests{}

	// An older core reports no policy: nothing to compare, the sample still applies.
	syncDomainQuarantines(context.Background(), requests.request, service, nil, false,
		service.runtimeSampleToken(), quarantineTelemetry(nil, expiresAt, "a.example.com"))
	want := map[string]time.Time{"WLAN/a.example.com": expiresAt}
	requireBlockedDomainRecords(t, service, want)

	reported := true
	syncDomainQuarantines(context.Background(), requests.request, service, nil, false,
		service.runtimeSampleToken(), quarantineTelemetry(&reported, expiresAt, "b.example.com"))
	if len(requests.methods) != 0 {
		t.Fatalf("sent an update the core does not support: %#v", requests)
	}
	requireBlockedDomainRecords(t, service, want)
}

func TestSyncDomainQuarantinesDropsSampleFromBeforeRemoval(t *testing.T) {
	service := newBlockedDomainTestService(t, false)
	expiresAt := service.now().Add(30 * time.Minute)
	syncBlockedDomains(t, service, BlockedDomainEntry{Adapter: "WLAN", Domain: "a.example.com", ExpiresAt: expiresAt})
	reported := false
	token := service.runtimeSampleToken()
	if err := service.Remove("WLAN", "a.example.com"); err != nil {
		t.Fatal(err)
	}
	syncDomainQuarantines(context.Background(), (&recordedEngineRequests{}).request, service, nil, false,
		token, quarantineTelemetry(&reported, expiresAt, "a.example.com"))
	requireBlockedDomainRecords(t, service, nil)
}

func TestEvictAndCommit(t *testing.T) {
	params := map[string]any{"clear": true}
	capabilities := []string{domainQuarantineUpdateMethod}
	tests := []struct {
		name         string
		capabilities []string
		requestErr   error
		wantRequests int
		wantCommit   bool
	}{
		{name: "connected core", capabilities: capabilities, wantRequests: 1, wantCommit: true},
		{name: "core failure keeps record", capabilities: capabilities, requestErr: errors.New("timeout"), wantRequests: 1},
		{name: "no connected core or older core", wantCommit: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			requests := &recordedEngineRequests{err: test.requestErr}
			committed := false
			err := evictAndCommit(context.Background(), requests.request, test.capabilities, params, func() error {
				if len(requests.methods) != test.wantRequests {
					t.Fatal("commit ran before the core removed the record")
				}
				committed = true
				return nil
			})
			if !errors.Is(err, test.requestErr) || (test.requestErr == nil && err != nil) {
				t.Fatalf("error = %v", err)
			}
			if committed != test.wantCommit || len(requests.methods) != test.wantRequests {
				t.Fatalf("committed = %t, requests = %#v", committed, requests)
			}
		})
	}
}

func TestDomainMaintenanceSkipsBusyAndReplacedSessions(t *testing.T) {
	records := newBlockedDomainTestService(t, false)
	s := &EngineService{
		settings: records.settings, blockedDomains: records, lifecycleGate: make(chan struct{}, 1),
		runtimeGeneration: 3, runtimeBindingEnabled: true, runtimeDomainIsolation: true,
	}
	token := records.runtimeSampleToken()
	expires := records.now().Add(time.Hour)
	sample := quarantineTelemetry(nil, expires, "one.example.com")
	s.lifecycleGate <- struct{}{}
	s.reconcileQuarantines(context.Background(), 3, token, nil, sample)
	<-s.lifecycleGate
	s.reconcileQuarantines(context.Background(), 2, token, nil, sample)
	requireBlockedDomainRecords(t, records, nil)
	s.reconcileQuarantines(context.Background(), 3, token, nil, sample)
	requireBlockedDomainRecords(t, records, map[string]time.Time{"WLAN/one.example.com": expires})
}

func TestDomainMaintenanceOnlyMirrorsParticipatingLinks(t *testing.T) {
	records := newBlockedDomainTestService(t, true)
	expiry := records.now().Add(15 * time.Minute)
	syncBlockedDomains(t, records,
		BlockedDomainEntry{Adapter: "WLAN", Domain: "a.test", ExpiresAt: expiry},
		BlockedDomainEntry{Adapter: "Ethernet", Domain: "b.test", ExpiresAt: expiry},
	)
	s := &EngineService{
		settings: records.settings, blockedDomains: records, lifecycleGate: make(chan struct{}, 1),
		runtimeGeneration: 3, runtimeBindingEnabled: true,
	}
	// A session launched without isolation has no authority over saved
	// records, even if the next-launch preference has since been enabled.
	token := records.runtimeSampleToken()
	telemetry := telemetryResult{Adapters: []adapterTelemetry{{Name: "WLAN"}}}
	s.reconcileQuarantines(t.Context(), 3, token, nil, telemetry)
	both := map[string]time.Time{"WLAN/a.test": expiry, "Ethernet/b.test": expiry}
	requireBlockedDomainRecords(t, records, both)
	s.runtimeDomainIsolation = true
	s.reconcileQuarantines(t.Context(), 3, token, nil, telemetryResult{})
	requireBlockedDomainRecords(t, records, both)
	s.reconcileQuarantines(t.Context(), 3, token, nil, telemetry)
	requireBlockedDomainRecords(t, records, map[string]time.Time{"Ethernet/b.test": expiry})
	records.now = func() time.Time { return expiry }
	s.reconcileQuarantines(t.Context(), 3, token, nil, telemetry)
	requireBlockedDomainRecords(t, records, nil)
}

func TestDomainSyncCannotSkipExpiryOrMissingKeys(t *testing.T) {
	records := newBlockedDomainTestService(t, true)
	expires := records.now().Add(time.Minute)
	items := []BlockedDomainEntry{
		{Adapter: "WLAN", Domain: "a.test", ExpiresAt: expires},
		{Adapter: "WLAN", Domain: "b.test", ExpiresAt: expires},
	}
	syncBlockedDomains(t, records, items...)
	if !records.unchangedSample(items, true, records.now()) || records.unchangedSample(items, true, expires) {
		t.Fatal("unchanged sample bypassed expiry")
	}
	// A repeated key has the same count as the prior sample but lost b.test.
	dup := []BlockedDomainEntry{items[0], items[0]}
	if err := records.ReplaceRuntime(dup); err != nil {
		t.Fatal(err)
	}
	requireBlockedDomainRecords(t, records, map[string]time.Time{"WLAN/a.test": expires})
	records.now = func() time.Time { return expires }
	if err := records.ReplaceRuntime(items[:1]); err != nil || len(records.entries) != 0 {
		t.Fatal("matching expired values were retained", err)
	}
}

func TestDomainSyncReportsFailuresAndRetriesIdenticalSample(t *testing.T) {
	records := newBlockedDomainTestService(t, true)
	expires := records.now().Add(time.Minute)
	token := records.runtimeSampleToken()
	s := &EngineService{
		settings: records.settings, blockedDomains: records, lifecycleGate: make(chan struct{}, 1),
		runtimeGeneration: 3, runtimeBindingEnabled: true, runtimeDomainIsolation: true,
	}
	// A policy RPC failure must not trigger writes of the old sample.
	expiry := false
	sample := quarantineTelemetry(&expiry, expires, "save.test")
	request := &recordedEngineRequests{err: errors.New("policy failed")}
	err := syncDomainQuarantines(t.Context(), request.request, records, []string{domainQuarantineUpdateMethod}, true, token, sample)
	if !errors.Is(err, request.err) || len(records.entries) != 0 {
		t.Fatal(err)
	}
	// Policy changed while this now-obsolete sample was in flight.
	if err := records.replaceRuntimeSample(token, sample.DomainQuarantines, nil, false); err != nil || len(records.entries) != 0 {
		t.Fatal("sample published under a different policy", err)
	}
	expiry = true
	path := records.path
	records.path = t.TempDir()
	if err := s.reconcileQuarantines(t.Context(), 3, token, nil, sample); err == nil || !s.domainSyncFailed || len(records.entries) != 0 {
		t.Fatal("persistence failure hidden or failed save published", err)
	}
	records.path = path
	if err := s.reconcileQuarantines(t.Context(), 3, token, nil, sample); err != nil || s.domainSyncFailed {
		t.Fatal("failed sync was not retried", err)
	}
	requireBlockedDomainRecords(t, records, map[string]time.Time{"WLAN/save.test": expires})
}

func TestEvictDomainQuarantinesReportsBusyLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the lifecycle timeout")
	}
	service := &EngineService{lifecycleGate: make(chan struct{}, 1)}
	service.lifecycleGate <- struct{}{}
	committed := false
	err := service.evictDomainQuarantines(map[string]any{"clear": true}, func() error {
		committed = true
		return nil
	})
	if err == nil || committed {
		t.Fatalf("err = %v, committed = %t", err, committed)
	}
}
