package ui

import (
	"testing"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform"
)

type canceledPicker struct{ platform.DesktopHost }

func (canceledPicker) OpenJSONFile(string) (string, error) { return "", nil }

func TestCancelImportDoesNotContactAgentOrReturnReplacement(t *testing.T) {
	bridge := New(agentclient.Application{}, canceledPicker{})
	reply, err := bridge.Invoke("routing.import", "[]")
	if err != nil || reply != "null" {
		t.Fatalf("canceled import returned %q, %v", reply, err)
	}
}

func TestOnlyInstallerTransfersUseLongerDeadlines(t *testing.T) {
	for _, method := range []string{"update.download", "update.redownload"} {
		if got := invokeTimeout(method); got <= 4*15*time.Minute {
			t.Fatalf("%s expires before the Agent's mirror attempts: %s", method, got)
		}
	}
	for _, method := range []string{"update.progress", "update.install", "update.check", "config.patch", "state.get"} {
		if invokeTimeout(method) != 200*time.Second {
			t.Fatal("changed deadline for", method)
		}
	}
}
