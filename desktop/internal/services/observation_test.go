package services

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

func TestHomeTelemetryExcludesConnectionDetails(t *testing.T) {
	calls := 0
	request := func(_ context.Context, method string, input, _ any) error {
		calls++
		params, ok := input.(map[string]any)
		if method != "engine.telemetry" || !ok || params["include_connections"] != false {
			t.Fatalf("home must request aggregate telemetry only, got %s %+v", method, input)
		}
		return nil
	}
	if _, err := sampleTelemetry(t.Context(), engineStatusResult{}, request); err != nil || calls != 1 {
		t.Fatalf("fallback sampled %d times: %v", calls, err)
	}
}

func TestEmbeddedTelemetryDoesNotResampleZero(t *testing.T) {
	var status engineStatusResult
	if err := json.Unmarshal([]byte(`{"engine":{"state":"running"},"proxy":{"telemetry":{"total":{"connections":0,"bytes_down":0}}}}`), &status); err != nil {
		t.Fatal(err)
	}
	calls := 0
	request := func(_ context.Context, method string, _ any, out any) error {
		if method != "engine.telemetry" {
			t.Fatal(method)
		}
		calls++
		out.(*telemetryResult).Total.Connections = 3
		return nil
	}
	got, err := sampleTelemetry(context.Background(), status, request)
	if err != nil || got.Total.Connections != 0 || calls != 0 {
		t.Fatal(err, got, calls)
	}
	got, err = sampleTelemetry(context.Background(), engineStatusResult{}, request)
	if err != nil || got.Total.Connections != 3 || calls != 1 {
		t.Fatal(err, got, calls)
	}
}

func TestIdleReadsDoNotLaunchCore(t *testing.T) {
	settings := config.Open(t.TempDir(), config.Autostart{Enabled: func() (bool, error) {
		t.Fatal("idle telemetry or tray queried the autostart registry")
		return false, nil
	}})
	client := engineclient.New()
	defer client.Close()
	service := &EngineService{client: client, settings: settings}
	if status, err := service.Snapshot(); err != nil || status.Phase != "stopped" || status.CoreConnected {
		t.Fatal(status, err)
	}
	if tray, err := service.TrayStatus(); err != nil || tray.Phase != "stopped" {
		t.Fatal(tray, err)
	}
	if connections, err := service.Connections(); err != nil || connections.Phase != "stopped" {
		t.Fatal(connections, err)
	}
	if client.Hello().ProtocolVersion != 0 || len(client.LastLaunchReport().Attempts) > 0 {
		t.Fatal("status read launched a core")
	}
}

func TestMaintenanceRequiresConfirmedIdleBeforeAnyCoreLaunch(t *testing.T) {
	client := engineclient.New()
	defer client.Close()
	for _, state := range []string{"closing", "running", "recovering", "proxy"} {
		t.Run(state, func(t *testing.T) {
			s := &EngineService{client: client, lifecycleGate: make(chan struct{}, 1)}
			switch state {
			case "closing":
				s.closing = true
			case "running":
				s.runtimeBindingEnabled = true
			case "recovering":
				s.runtimeBindingRecovery = &runtimeBindingRecovery{}
			case "proxy":
				s.recovery.pending = "recovery pending"
			}
			if _, err := s.RepairWFP(); err == nil {
				t.Fatal("repair accepted without confirmed idle")
			}
			if _, err := s.SaveDiagnosticSelection(nil); err == nil {
				t.Fatal("diagnostic edit accepted without confirmed idle")
			}
			if len(client.LastLaunchReport().Attempts) != 0 || len(s.lifecycleGate) != 0 {
				t.Fatal("rejection initiated Core or leaked lifecycle ownership")
			}
		})
	}
}
