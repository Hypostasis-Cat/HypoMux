package services

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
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
func TestUnexpectedCoreLossEndsOwnedSessionEvenWithoutUI(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := NewSettingsService()
	s := &EngineService{settings: settings, client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
	defer s.client.Close()
	s.rememberRuntimeBindingsLocked("proxy", []AdapterView{{ID: "a"}}, AdapterView{})
	s.last.at = time.Now()
	s.reconcileCoreLoss()
	snap, err := s.Snapshot()
	if err != nil || snap.Phase != "failed" || snap.Reason == "" || s.runtimeBindingEnabled || len(s.runtimeBindings) != 0 || !s.last.at.IsZero() {
		t.Fatalf("lost state: %+v, %v", snap, err)
	}
	s.reconcileCoreLoss()
	after, err := s.Stop()
	if err != nil || after.Phase != "stopped" || after.CoreConnected {
		t.Fatal(after, err)
	}
}
