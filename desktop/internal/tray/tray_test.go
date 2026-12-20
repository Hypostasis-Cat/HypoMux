package tray

import "testing"

func TestTrayCannotRestartWhileBusyOrUncertain(t *testing.T) {
	for _, phase := range []string{"starting", "running", "degraded", "waiting_network", "failed", "unknown", "stopping", "stopped"} {
		status, cmd, start, enabled := (Status{Phase: phase, Mode: "tun"}).label()
		if status == "" || cmd == "" || start != (phase == "stopped") || enabled != (phase != "stopping") {
			t.Fatal(phase, status, cmd)
		}
	}
}
