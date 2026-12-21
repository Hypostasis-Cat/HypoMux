package tray

import "testing"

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
