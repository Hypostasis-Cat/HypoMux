package services

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

type fakeProxyGuard struct {
	done     chan struct{}
	restored int
	err      error
}

func (g *fakeProxyGuard) Done() <-chan struct{} { return g.done }

func (g *fakeProxyGuard) Dismiss() {}

func (g *fakeProxyGuard) Restore() (string, error) { g.restored++; return "", g.err }

func TestProxyGuardRecoveryIsScopedToTheCommittedSession(t *testing.T) {
	for _, scenario := range []string{"replaced", "manual", "restart", "restore", "failure"} {
		t.Run(scenario, func(t *testing.T) {
			client := engineclient.New()
			defer client.Close()
			s := &EngineService{client: client, lifecycleGate: make(chan struct{}, 1), runtimeProxy: &ProxySession{SystemProxyTakeover: scenario != "manual", HTTPPort: 18081}}
			lost := &fakeProxyGuard{done: make(chan struct{})}
			next := &fakeProxyGuard{done: make(chan struct{})}
			s.recovery.guard = lost
			if scenario == "replaced" {
				s.recovery.guard = next
			}
			if scenario == "failure" {
				lost.err = errors.New("cannot restore")
			}
			close(lost.done)
			calls := 0
			s.watchProxyGuard(lost, func() (proxyGuard, error) {
				calls++
				if scenario == "restart" {
					return next, nil
				}
				return nil, errors.New("replacement unavailable")
			})
			switch scenario {
			case "manual", "replaced":
				if calls != 0 || lost.restored != 0 || next.restored != 0 {
					t.Fatal("touched another session")
				}
			case "failure":
				if lost.restored != 1 || s.recovery.pending == "" || !s.runtimeProxy.SystemProxyTakeover || s.recovery.guard != lost {
					t.Fatal("lost failed restore")
				}
			case "restart":
				if calls != 1 || lost.restored != 0 || s.recovery.guard != next || s.recovery.protectionNotice == "" {
					t.Fatal("helper not replaced")
				}
				close(next.done)
				deadline := time.Now().Add(2 * time.Second)
				for time.Now().Before(deadline) {
					s.mu.Lock()
					manual := !s.runtimeProxy.SystemProxyTakeover
					s.mu.Unlock()
					if manual {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				if err := s.acquireLifecycle(t.Context()); err != nil {
					t.Fatal(err)
				}
				defer s.releaseLifecycle()
				if next.restored != 1 || calls != 1 || s.runtimeProxy.SystemProxyTakeover {
					t.Fatal("second failure did not revoke takeover")
				}
			case "restore":
				if calls != 1 || lost.restored != 1 || s.runtimeProxy.SystemProxyTakeover || s.runtimeProxy.HTTPPort != 18081 || s.recovery.guard != nil || !strings.Contains(s.recovery.protectionNotice, "撤销接管") {
					t.Fatal("expected port-only fallback")
				}
			}
		})
	}
}

func TestStartupProxyRecoveryRetriedOnlyUntilSuccess(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	s := &EngineService{settings: config.New(), client: engineclient.New(), lifecycleGate: make(chan struct{}, 1)}
	defer s.client.Close()
	attempts := 0
	s.recovery.retryProxyStartup = func() (string, error) {
		attempts++
		if attempts == 1 {
			return "", errors.New("temporary read failure")
		}
		return "请检查 Windows 系统代理设置。", nil
	}
	if got, err := s.Stop(); err == nil || !got.CleanupPending || s.recovery.retryProxyStartup == nil {
		t.Fatal(got, err)
	}
	after, err := s.Stop()
	if err != nil || after.CleanupPending || !strings.HasPrefix(after.Reason, "提示：") || s.recovery.retryProxyStartup != nil {
		t.Fatal(after, err)
	}
	polled, err := s.Snapshot()
	if err != nil || polled.Reason != after.Reason || polled.Phase != "stopped" {
		t.Fatal(polled, err)
	}
	if _, err := s.Stop(); err != nil || attempts != 2 {
		t.Fatal(err, attempts)
	}
}
