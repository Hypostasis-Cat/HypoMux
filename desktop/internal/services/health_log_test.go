package services

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestHealthChangesReplayOnceWithoutBindingIdentity(t *testing.T) {
	var report telemetryResult
	err := json.Unmarshal([]byte(`{
 "started_at":"2026-12-20T00:00:00Z",
 "adapters":[{"name":"private-NIC","health_state":"healthy","ipv6_health":{"state":"healthy","tcp":{"phase":"paused","rounds":3,"reason":"connect_timeout","retry_at":"2026-12-20T00:01:02Z"}}}],
 "health_changes":[{"sequence":3,"adapter":"private-NIC","family":"ipv6","transport":"tcp","phase":"limited","rounds":2,"reason":"unreachable"},
 {"sequence":4,"adapter":"private-NIC","family":"ipv6","transport":"tcp","phase":"paused","rounds":3,"reason":"connect_timeout","retry_at":"2026-12-20T00:01:02Z"}]}`), &report)
	if err != nil {
		t.Fatal(err)
	}
	a := report.Adapters[0]
	if a.IPv6Health.TCP == nil || a.IPv6Health.TCP.RetryAt == nil || a.IPv6Health.TCP.Phase != "paused" || a.IPv4Health.TCP != nil {
		t.Fatal("lost scoped health detail")
	}
	links := []AdapterRuntime{{ID: "sensitive-id", Connections: 12, DownloadBPS: 1234, RateValid: true}}
	var cursor healthCursor
	changes := cursor.collect(report, links)
	if len(changes) != 2 || changes[0]["missed_changes"] != uint64(2) || changes[1]["rounds"] != 3 || changes[1]["connections"] != 12 || changes[1]["download_bps"] != float64(1234) {
		t.Fatalf("changes=%v", changes)
	}
	data, err := json.Marshal(changes)
	if err != nil || strings.Contains(string(data), "sensitive-id") || strings.Contains(string(data), "private-NIC") {
		t.Fatalf("unexpected log: %s, %v", data, err)
	}
	if len(cursor.collect(report, links)) != 0 {
		t.Fatal("duplicate changes")
	}
	report.StartedAt = report.StartedAt.Add(time.Hour)
	if len(cursor.collect(report, links)) != 2 {
		t.Fatal("new session did not reset sequence")
	}
}
