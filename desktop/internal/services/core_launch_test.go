package services

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
)

func TestLaunchStagesAndIndependentCleanup(t *testing.T) {
	for _, tc := range []struct {
		name, state, mode, fail string
		want                    []string
	}{
		{"status not confirmed", "stopped", "proxy", "engine.status", []string{"engine.status"}},
		{"preexisting session", "running", "proxy", "", []string{"engine.status"}},
		{"failed state cannot reset", "failed", "tun", "engine.stop", []string{"engine.status", "engine.stop"}},
		{"start reply lost", "stopped", "tun", "engine.start", []string{"engine.status", "engine.start", "tun.deactivate", "engine.stop"}},
		{"proxy claim failed", "stopped", "proxy", "activate", []string{"engine.status", "engine.start", "activate", "restore", "engine.stop"}},
		{"TUN activation failed", "stopped", "tun", "activate", []string{"engine.status", "engine.start", "activate", "tun.deactivate", "engine.stop"}},
		{"applied", "failed", "proxy", "", []string{"engine.status", "engine.stop", "engine.start", "activate"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls []string
			tx := coreLaunch{mode: tc.mode}
			tx.request = func(step context.Context, method string, _ any, out any) error {
				if step.Err() != nil {
					t.Fatal("expired context reused for cleanup")
				}
				calls = append(calls, method)
				if method == tc.fail {
					cancel()
					return context.Canceled
				}
				if method == "engine.status" {
					out.(*engineStatusResult).Engine.State = tc.state
				}
				return nil
			}
			err := tx.run(ctx, nil, func(engineStartResult) error {
				calls = append(calls, "activate")
				if tc.mode == "proxy" {
					tx.restoreProxy = func() error { calls = append(calls, "restore"); return nil }
				}
				if tc.fail == "activate" {
					cancel()
					return ctx.Err()
				}
				return nil
			})
			if (err == nil) != (tc.name == "applied") || !slices.Equal(tc.want, calls) {
				t.Fatalf("calls %v error %v", calls, err)
			}
		})
	}
}

// A Stop can arrive while CommitStart is flushing the profile. Even the
// last handoff to the running state must be cancellable, and a lost intent
// must still be inside the transaction that releases Core and proxy/TUN.
func TestCoreLaunchStopBeforePublicationRollsBack(t *testing.T) {
	for _, mode := range []string{"tun", "proxy"} {
		t.Run(mode, func(t *testing.T) {
			s := &EngineService{}
			a := startAttempt{service: s, mode: mode}
			if err := a.begin(); err != nil {
				t.Fatal(err)
			}
			var calls []string
			tx := coreLaunch{mode: mode, request: func(ctx context.Context, method string, _ any, out any) error {
				calls = append(calls, method)
				if method == "engine.status" {
					out.(*engineStatusResult).Engine.State = "stopped"
				}
				return ctx.Err()
			}}
			err := tx.run(t.Context(), nil, func(engineStartResult) error {
				if mode == "proxy" {
					tx.restoreProxy = func() error { calls = append(calls, "restore"); return nil }
				}
				s.cancelRuntimeBindingRefresh()
				_, err := a.publish(t.Context())
				return err
			})
			want := []string{"engine.status", "engine.start", "tun.deactivate", "engine.stop"}
			if mode == "proxy" {
				want[2] = "restore"
			}
			if !errors.Is(err, context.Canceled) || s.runtimeBindingEnabled || s.runtimeProxy != nil || !slices.Equal(calls, want) {
				t.Fatalf("late publication after Stop: err=%v monitoring=%v calls=%v", err, s.runtimeBindingEnabled, calls)
			}
		})
	}
}

func TestLaunchVerifiesListenersBeforeTakeover(t *testing.T) {
	for _, tc := range []struct {
		name, state, mode, http, socks string
		valid                          bool
	}{
		{"configured", "running", "proxy", "127.0.0.1:10801", "127.0.0.1:10800", true},
		{"not running", "starting", "proxy", "127.0.0.1:10801", "127.0.0.1:10800", false},
		{"other mode", "running", "tun_tcp_pool", "127.0.0.1:10801", "127.0.0.1:10800", false},
		{"exposed", "running", "proxy", "0.0.0.0:10801", "127.0.0.1:10800", false},
		{"ports swapped", "running", "proxy", "127.0.0.1:10800", "127.0.0.1:10801", false},
		{"missing socks", "running", "proxy", "127.0.0.1:10801", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			attempt := startAttempt{mode: "proxy", settings: config.Profile{Settings: config.Settings{HTTPPort: 10801, SOCKSPort: 10800}}}
			var claimed, stopped bool
			tx := coreLaunch{mode: attempt.mode, request: func(_ context.Context, method string, _ any, out any) error {
				switch method {
				case "engine.status":
					out.(*engineStatusResult).Engine.State = "stopped"
				case "engine.start":
					*out.(*engineStartResult) = engineStartResult{State: engineState{State: tc.state}, Mode: tc.mode, Endpoints: engineEndpoints{HTTP: tc.http, SOCKS: tc.socks}}
				case "engine.stop":
					stopped = true
				}
				return nil
			}}
			err := tx.run(t.Context(), nil, func(started engineStartResult) error {
				if err := attempt.confirmListeners(started); err != nil {
					return err
				}
				claimed = true
				return nil
			})
			if claimed != tc.valid || stopped == tc.valid || (err == nil) != tc.valid {
				t.Fatalf("claimed=%t stopped=%t err=%v", claimed, stopped, err)
			}
		})
	}
}

func TestLaunchVerifiesDynamicTUNChannels(t *testing.T) {
	attempt := startAttempt{mode: "tun"}
	attempt.network.Channels = []networkplan.Channel{{Name: "aggregation"}, {Name: "nic_a"}}
	const local = "127.0.0.1:41123"
	for _, tc := range []struct {
		name     string
		channels map[string]string
		valid    bool
	}{
		{"sparse plan", map[string]string{"aggregation": local, "nic_a": "127.0.0.1:59123"}, true},
		{"duplicate", map[string]string{"aggregation": local, "nic_a": local}, false},
		{"missing", map[string]string{"aggregation": local}, false},
		{"name changed", map[string]string{"aggregation": local, "nic_b": "127.0.0.1:59123"}, false},
		{"unexpected", map[string]string{"aggregation": local, "nic_a": "127.0.0.1:59123", "extra": "127.0.0.1:59124"}, false},
		{"not loopback", map[string]string{"aggregation": local, "nic_a": "192.0.2.1:59123"}, false},
		{"zero port", map[string]string{"aggregation": local, "nic_a": "127.0.0.1:0"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := engineStartResult{State: engineState{State: "running"}, Mode: "tun_tcp_pool", Endpoints: engineEndpoints{Channels: tc.channels}}
			if err := attempt.confirmListeners(started); (err == nil) != tc.valid {
				t.Fatalf("unexpected validation result: %v", err)
			}
		})
	}
}

func TestReleaseNetworkReportsEveryFailure(t *testing.T) {
	a, b, c := errors.New("proxy"), errors.New("tun"), errors.New("core")
	err := releaseNetwork(context.Background(), func(ctx context.Context, m string, _ any, _ any) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("unbounded release")
		}
		if m == "tun.deactivate" {
			return b
		}
		return c
	}, true, func() error { return a })
	if !errors.Is(err, a) || !errors.Is(err, b) || !errors.Is(err, c) {
		t.Fatal(err)
	}
}

func TestReleaseNetworkDoesNotTreatRefusedStopAsSuccess(t *testing.T) {
	refused := &engineclient.RemoteError{Code: "invalid_state", Message: "transition in progress"}
	err := releaseNetwork(t.Context(), func(_ context.Context, method string, _ any, _ any) error {
		return refused
	}, true, nil)
	if !errors.Is(err, refused) {
		t.Fatalf("stop failure lost: %v", err)
	}
}

func TestLaunchTracksIncompleteRollbackSeparatelyFromStartFailure(t *testing.T) {
	startErr, cleanupErr := errors.New("startup failed"), errors.New("cleanup failed")
	tx := coreLaunch{mode: "proxy", request: func(_ context.Context, m string, _ any, out any) error {
		switch m {
		case "engine.status":
			out.(*engineStatusResult).Engine.State = "stopped"
		case "engine.start":
			return startErr
		case "engine.stop":
			return cleanupErr
		}
		return nil
	}}
	err := tx.run(t.Context(), nil, func(engineStartResult) error { return nil })
	if !errors.Is(err, startErr) || !errors.Is(err, cleanupErr) || !errors.Is(tx.cleanupErr, cleanupErr) {
		t.Fatal(err, tx.cleanupErr)
	}
}

func TestUnexpectedCoreLossEndsOwnedSessionEvenWithoutUI(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	s := &EngineService{settings: settings, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
	defer s.client.Close()
	s.rememberRuntimeBindingsLocked("proxy", []AdapterView{{ID: "a"}}, AdapterView{})
	sample := EngineSnapshot{StartedAt: time.Now(), SampledAt: time.Now()}
	s.throughput.Update(&sample, 100, 100)
	s.reconcileCoreLoss()
	snap, err := s.Snapshot()
	sample.SampledAt = sample.SampledAt.Add(time.Second)
	s.throughput.Update(&sample, 200, 200)
	if err != nil || snap.Phase != "failed" || snap.Reason == "" || s.runtimeBindingEnabled || len(s.runtimeBindings) != 0 || sample.DownloadBPS != 0 || sample.UploadBPS != 0 {
		t.Fatalf("lost state: %+v, %v", snap, err)
	}
	s.reconcileCoreLoss()
	after, err := s.Stop()
	if err != nil || after.Phase != "stopped" || after.CoreConnected {
		t.Fatal(after, err)
	}
}
