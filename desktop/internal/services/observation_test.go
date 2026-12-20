package services

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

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
	settings := &SettingsService{settings: DefaultSettings(), autostartEnabled: func() (bool, error) { return false, nil }}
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
