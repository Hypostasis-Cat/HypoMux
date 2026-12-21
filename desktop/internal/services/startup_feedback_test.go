package services

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestMigrationErrorIdentifiesAndPreservesLegacyFile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows user profile migration")
	}
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HYPOMUX_DATA_DIR", filepath.Join(home, "new"))
	path := filepath.Join(home, ".hypomux", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"socks_port":10800,"http_port":10800}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	s := config.New()
	if s.StartupError() == nil || s.StartupErrorPath() != path || !strings.Contains(s.StartupError().Error(), "http_port=10800") {
		t.Fatalf("incorrect migration guidance: %s / %v", s.StartupErrorPath(), s.StartupError())
	}
	if _, err := s.UpdateFields(config.Settings{Language: "en"}, []string{"language"}); err == nil {
		t.Fatal("failed migration allowed overwrite")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(data) {
		t.Fatal("legacy input changed")
	}
	if _, err := os.Stat(s.ConfigPath()); !os.IsNotExist(err) {
		t.Fatalf("unexpected destination file: %v", err)
	}
}

func TestPreflightEnvironmentAllowsStartButInvalidSourcesStillBlock(t *testing.T) {
	platform := tunPlatformSnapshot{PrivilegeBrokerAvailable: true, WFPReady: true,
		RouteScanError: "timeout", NetworkRisks: []string{"Hyper-V virtual adapter", "ICS running"}}
	s := testTunService(t, platform)
	snapshot, err := s.Preflight([]string{"ethernet"})
	if err != nil || !snapshot.Ready {
		t.Fatalf("unexpected failure: %v %+v", err, snapshot)
	}
	for _, issue := range snapshot.Issues {
		if issue.Level != "info" {
			t.Fatalf("environment raised a warning: %+v", issue)
		}
	}
	platform.DefaultRouteAliases = []string{"Clash"}
	s.inspectPlatform = func(context.Context, bool) tunPlatformSnapshot { return platform }
	snapshot, _ = s.Preflight([]string{"ethernet"})
	if !snapshot.Ready || !hasTunIssue(snapshot, "foreign_tun") {
		t.Fatal("route overlap should be visible without vetoing startup")
	}
	s.listAdapters = func() ([]AdapterView, error) {
		return []AdapterView{
			{ID: "ethernet", Name: "Ethernet", Address: "172.22.63.37"},
			{ID: "wlan", Name: "WLAN", Address: "172.22.63.37"},
		}, nil
	}
	snapshot, _ = s.Preflight([]string{"ethernet", "wlan"})
	if snapshot.Ready || !hasTunIssue(snapshot, "duplicate_source_ip") {
		t.Fatal("duplicate source passed preflight")
	}
}
