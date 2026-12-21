package tray

import (
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
)

func TestTrayUsesCommittedProxyScopeUntilTheSessionStops(t *testing.T) {
	for _, test := range []struct {
		phase, mode   string
		active, saved bool
		zh, en        string
	}{
		{"running", "proxy", false, true, "本地代理", "Local proxy"},
		{"degraded", "proxy", true, false, "系统代理", "System proxy"},
		{"stopped", "proxy", false, true, "系统代理", "System proxy"},
		{"stopped", "proxy", true, false, "本地代理", "Local proxy"},
		{"running", "tun", false, true, "TUN", "TUN"},
	} {
		snap := observe.EngineSnapshot{
			Phase: test.phase, Mode: test.mode,
			ActiveProxy: &observe.ProxySession{SystemProxyTakeover: test.active},
		}
		for english, want := range map[bool]string{false: test.zh, true: test.en} {
			status, _, _, _ := FromSnapshot(snap, test.saved, english).label()
			if !strings.Contains(status, " · "+want+" · ") {
				t.Errorf("%+v: %q missing %q", test, status, want)
			}
		}
	}
}

func TestTrayOffersCancelWhileWaitingForLoginNetwork(t *testing.T) {
	snap := observe.EngineSnapshot{Phase: "waiting_network", Mode: "proxy"}
	status, command, start, enabled := FromSnapshot(snap, false, true).label()
	if status != "HypoMux · Local proxy · Waiting for network" || command != "Cancel wait" || start || !enabled {
		t.Fatal(status, command, start, enabled)
	}
	snap.Stale = true
	if FromSnapshot(snap, false, false).Phase != "unknown" {
		t.Fatal("stale status must be marked unknown")
	}
}

func TestRepairTrayOnlyOffersInstructions(t *testing.T) {
	for _, english := range []bool{true, false} {
		s := Status{Phase: "repair", English: english}
		status, command, start, enabled := s.label()
		if status != s.text("HypoMux · 配置只读", "HypoMux · Read-only configuration") ||
			command != s.text("查看修复说明", "View repair instructions") || start || !enabled {
			t.Fatal(status, command, start, enabled)
		}
	}
}

func TestTrayOffersCleanupInsteadOfStartingANewSession(t *testing.T) {
	s := Status{Phase: "failed", Mode: "proxy", CleanupPending: true}
	for _, en := range []bool{false, true} {
		s.English = en
		_, cmd, start, enabled := s.label()
		if start || !enabled || cmd != s.text("重试恢复网络", "Retry network cleanup") {
			t.Fatal(cmd, start, enabled)
		}
	}
}

func TestTrayCannotRestartWhileBusyOrUncertain(t *testing.T) {
	for _, phase := range []string{"starting", "running", "degraded", "waiting_network", "failed", "unknown", "stopping", "stopped"} {
		status, cmd, start, enabled := (Status{Phase: phase, Mode: "tun"}).label()
		if status == "" || cmd == "" || start != (phase == "stopped") || enabled != (phase != "stopping") {
			t.Fatal(phase, status, cmd)
		}
	}
}
