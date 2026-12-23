package services

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

func TestTUNTrafficRecoversAndStopsWithSession(t *testing.T) {
	var attempts atomic.Int32
	stopped := make(chan struct{})
	next := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/traffic" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("expected an authenticated speed stream")
			return
		}
		if attempts.Add(1) == 1 {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		defer close(stopped)
		fmt.Fprintln(w, `{"up":0,"down":0}`)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			return
		case <-next:
		}
		fmt.Fprintln(w, `{"up":512,"down":8388608}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	traffic := startTUNTraffic(clashAPIConfig{Endpoint: server.Listener.Addr().String(), Secret: "test"})
	defer traffic.cancel()
	waitFor := func(want observe.Rate) *observe.Rate {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if rate := traffic.current(time.Now()); rate != nil && *rate == want {
				return rate
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("missing TUN reading", want)
		return nil
	}
	idle := waitFor(observe.Rate{})
	close(next)
	waitFor(observe.Rate{Download: 8 << 20, Upload: 512})
	if *idle != (observe.Rate{}) || attempts.Load() != 2 || traffic.current(time.Now().Add(tunTrafficTimeout)) != nil {
		t.Fatal("mutated history, duplicated subscription or stale reading")
	}
	s := &EngineService{activeTUN: tunRuntime{traffic: traffic}}
	s.beginTransitionLocked("stopping")
	if s.activeTUN.traffic != nil {
		t.Fatal("old stream survived a session switch")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("network read was not canceled")
	}
}

func TestTUNTrafficRejectsMissingOrInvalidSamples(t *testing.T) {
	for _, config := range []clashAPIConfig{
		{}, {Endpoint: "127.0.0.1:1234"}, {Endpoint: "192.0.2.1:1234", Secret: "test"},
	} {
		if traffic := startTUNTraffic(config); traffic != nil {
			traffic.cancel()
			t.Fatal("invalid endpoint subscribed")
		}
	}
	for _, line := range []string{`{}`, `{"up":0}`, `{"up":null,"down":2}`, `{"up":1,"down":-1}`, strings.Repeat(" ", 2048) + `{"up":3,"down":2}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintln(w, line)
		}))
		var traffic tunTraffic
		traffic.stream(t.Context(), clashAPIConfig{Endpoint: server.Listener.Addr().String(), Secret: "test"})
		server.Close()
		if traffic.current(time.Now()) != nil {
			t.Fatal("malformed frame produced a rate")
		}
	}
}
