package services

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestApprovedStopCannotStopReplacementCoreSession(t *testing.T) {
	devices := []AdapterView{{ID: "one", Name: "fixture-one", Address: "127.0.0.1", Operational: true, Selected: true, Weight: 1}}
	s, ctx := startLoopbackProxy(t, &devices)
	old := ApprovedPlan{Revisions: s.settings.Revisions()}
	old.PinSession(s, true)
	same, err := s.StartContext(ctx, "proxy")
	if err != nil || old.SessionID() == "" || same.SessionID != old.SessionID() {
		t.Fatal("duplicate start changed session", err)
	}
	if _, err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	next, err := s.StartContext(ctx, "proxy")
	if err != nil || next.SessionID == "" || next.SessionID == old.SessionID() {
		t.Fatal("new session not identified", err)
	}
	if _, err := s.StopApproved(ctx, old); !errors.Is(err, config.ErrPlanChanged) {
		t.Fatal("stale stop was accepted", err)
	}
	snap, err := s.Snapshot()
	if err != nil || snap.SessionID != next.SessionID || snap.ActiveProxy == nil {
		t.Fatal("replacement affected by stale approval", err)
	}
	p := ApprovedPlan{Revisions: s.settings.Revisions()}
	p.PinSession(s, true)
	off, err := s.StopApproved(ctx, p)
	if err != nil || off.Phase != "stopped" || off.SessionID != "" {
		t.Fatal("could not stop matching session", err)
	}
}

// Use two synthetic Windows bindings and real IPv4 sockets. A receipt alone
// does not prove that a new connection used the intended egress.
func TestApprovedNetworkEditCoreLoopback(t *testing.T) {
	devices := []AdapterView{
		{ID: "one", Name: "fixture-one", Address: "127.0.0.1", Operational: true, Selected: true, Weight: 1},
		{ID: "two", Name: "fixture-two", Address: "127.0.0.2", Operational: true, Weight: 1},
	}
	s, ctx := startLoopbackProxy(t, &devices)
	initial, err := s.Snapshot()
	if err != nil || initial.ActiveProxy == nil || initial.ActiveProxy.SystemProxyTakeover {
		t.Fatal("expected a manual proxy", err)
	}
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		addr, _, _ := net.SplitHostPort(r.RemoteAddr)
		_, _ = io.WriteString(w, addr)
	}))
	defer origin.Close()
	endpoint := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(initial.ActiveProxy.HTTPPort))}
	tr := &http.Transport{Proxy: http.ProxyURL(endpoint), DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 3 * time.Second}
	check := func(want string) {
		t.Helper()
		resp, err := client.Get(origin.URL)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || string(b) != want {
			t.Fatalf("expected %s, got %q (%v)", want, b, err)
		}
	}
	apply := func(change config.NetworkEdit) error {
		t.Helper()
		inv, err := s.availableRuntimeAdapters()
		if err != nil {
			t.Fatal(err)
		}
		return s.ApplyNetwork(ctx, change, ApprovedPlan{Revisions: s.settings.Revisions(), Adapters: PinAdapterConsent(inv)}, s.NetworkScope())
	}
	check(devices[0].Address)
	edit := config.NetworkEdit{Selected: []string{"two"}, Strategy: "weighted", Weights: map[string]int{"two": 4}}
	if err := apply(edit); err == nil {
		t.Fatal("selected unapproved device")
	}
	if _, err := s.SetEgressAllowed("two", true); err != nil {
		t.Fatal(err)
	}
	if err := apply(edit); err != nil {
		t.Fatal(err)
	}
	check(devices[1].Address)
	if err := apply(config.NetworkEdit{Weights: map[string]int{"two": 9}}); err != nil {
		t.Fatal(err)
	}
	if err := apply(config.NetworkEdit{Mode: "tun"}); err == nil {
		t.Fatal("switched active mode")
	}
	check(devices[1].Address)
	after, err := s.Snapshot()
	pool := s.NetworkScope().Members
	if err != nil || !after.StartedAt.Equal(initial.StartedAt) || len(pool) != 1 || pool[0].ID != "two" || pool[0].Weight != 9 || config.New().Cached().AdapterWeights["two"] != 9 {
		t.Fatal("restart or incomplete edit", pool, err)
	}
}
