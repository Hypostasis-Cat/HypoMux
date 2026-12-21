//go:build windows

package services

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestRealWindowsAdapterDiagnostic(t *testing.T) {
	if os.Getenv("HYPOMUX_RUN_DIAGNOSTIC_TEST") != "1" {
		t.Skip("set HYPOMUX_RUN_DIAGNOSTIC_TEST=1 for the explicit Windows adapter diagnostic")
	}
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	settings := config.New()
	adapters := NewAdapterService(settings)
	available, err := adapters.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(available) == 0 {
		t.Skip("no active IPv4 or IPv6 adapter is available")
	}
	if name := os.Getenv("HYPOMUX_NETWORK_TEST_ADAPTER"); name != "" {
		found := false
		for index, adapter := range available {
			if adapter.Name == name {
				available[0], available[index] = available[index], available[0]
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("requested diagnostic adapter is unavailable: %s", name)
		}
	}
	if (available[0].Address != "" && available[0].Metric < 0) || (available[0].Address == "" && available[0].IPv6Metric < 0) {
		t.Fatalf("Windows adapter metadata was not resolved: %+v", available[0])
	}

	logs := newSupportLogStore(filepath.Join(t.TempDir(), "logs", "app.log"))
	service := NewDiagnosticsService(settings, adapters, logs, nil)
	// The active family can change between the discovery above and the
	// actual run, e.g. while a WLAN prefix is being renewed.
	var selected AdapterView
	var last []AdapterView
	var rescanErr error
	service.listAdapters = func() ([]AdapterView, error) {
		scan, err := adapters.List()
		if selected.ID == "" {
			for _, item := range scan {
				if item.ID == available[0].ID {
					selected = item.Clone()
					break
				}
			}
		} else {
			last, rescanErr = scan, err
		}
		return scan, err
	}
	snapshot, err := service.Run([]string{available[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.State != "completed" || snapshot.Completed != 1 || len(snapshot.Results) != 1 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	result := snapshot.Results[0]
	t.Logf("native adapter diagnostic sent=%d received=%d bound_tcp=%t status=%s", result.Sent, result.Received, result.BoundTCPOK, result.Status)
	target := diagnosticTargetIPv4
	if selected.Address == "" {
		target = diagnosticTargetIPv6
	}
	if result.Sent != diagnosticProbeCount || result.TargetIP != target || result.AdapterID != selected.ID || result.BoundTCPDetail == "" {
		t.Fatal("missing adapter, ICMP or TCP evidence")
	}
	want := []string{"source_binding", "gateway", "dns", "metric"}
	if selected.Address != "" {
		want = append(want, "ipv4_connectivity")
	}
	if selected.SourceIPv6 != "" {
		want = append(want, "ipv6_connectivity")
	}
	want = append(want, "scope")
	if rescanErr != nil || !diagnosticAdapterUnchanged(selected, last) {
		want = append(want, "environment")
		if result.Status != "unverified" {
			t.Fatal("kept an obsolete diagnosis after a network change")
		}
		for _, after := range last {
			if after.ID == selected.ID {
				t.Logf("recheck changed IPv4=%t IPv6=%t gateway=%t DNS=%t metric=%t index=%t active=%t", selected.Address != after.Address, selected.SourceIPv6 != after.SourceIPv6, selected.Gateway != after.Gateway || selected.IPv6Gateway != after.IPv6Gateway, !slices.Equal(selected.DNSServers, after.DNSServers), selected.Metric != after.Metric || selected.IPv6Metric != after.IPv6Metric, selected.IfIndex != after.IfIndex || selected.IPv6IfIndex != after.IPv6IfIndex, after.Operational)
			}
		}
	}
	got := make([]string, 0, len(result.Checks))
	for _, check := range result.Checks {
		got = append(got, check.Key)
		switch check.Key {
		case "ipv4_connectivity", "ipv6_connectivity":
			if check.Detail == "" || check.Level != "pass" && check.Level != "warn" {
				t.Fatal("missing family evidence", check.Key)
			}
			t.Logf("%s=%s reason=%s", check.Key, check.Level, check.Reason)
		case "environment":
			if check.Level != "warn" || check.Detail == "" {
				t.Fatal("missing environment warning")
			}
		case "scope":
			if check.Level != "info" || check.Detail == "" {
				t.Fatal("missing scope statement")
			}
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("diagnostic checks %v, want %v", got, want)
	}
	if len(logs.Snapshot().Sessions) != 1 {
		t.Fatal("diagnostic support-log session was not recorded")
	}
}
