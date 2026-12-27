package engineclient

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRouteMonitorPrivatePipe(t *testing.T) {
	const row = `{"if_index":7,"state":"active","up_bps":180,"down_bps":640,"rtt_ms":10.5,"tcp":1,"udp":2}`
	m := new(RouteMonitor)
	read := func(rows string) error {
		return m.read(bufio.NewReader(strings.NewReader(`{"paths":[` + rows + "]}\n")))
	}
	for _, bad := range []string{"", row + "," + row, strings.Replace(row, "7", "null", 1),
		strings.Replace(row, "180", "-1", 1), strings.Replace(row, "active", "idle", 1), strings.Replace(row, "active", "raw error", 1),
		strings.Replace(row, "10.5", "60001", 1), strings.Replace(row, `"tcp":1`, `"tcp":512`, 1),
		strings.Replace(row, `"tcp":1`, `"user":"unexpected"`, 1), strings.Replace(row, `"tcp":1`, `"TCP":1,"tcp":2`, 1)} {
		if read(bad) == nil {
			t.Fatal("malformed sample accepted", bad)
		}
	}
	if m.Paths("a", false) != nil {
		t.Fatal("rejected sample published")
	}
	if err := read(row); err != nil {
		t.Fatal(err)
	}
	if read(strings.Replace(row, "7", "9", 1)) == nil {
		t.Fatal("changed slot")
	}
	p := m.Paths("remote_x", false)[0]
	if p.SampledAt.IsZero() || p.ExitID != "remote_x" || p.IfIndex != 7 || p.DownBPS != 640 || p.TCP != 1 || p.UDP != 2 {
		t.Fatal(p)
	}
	if p := m.Paths("remote_x", true)[0]; p.State != "offline" || p.DownBPS != 0 || p.TCP != 0 {
		t.Fatal(p)
	}
	m.latest.Load().at = time.Now().Add(-5 * time.Second)
	p = m.Paths("remote_x", false)[0]
	if p.State != "stale" || p.UpBPS+p.DownBPS != 0 || p.UDP+p.TCP != 0 {
		t.Fatal(p)
	}
	data, err := json.Marshal(p)
	if err != nil || !strings.Contains(string(data), `"up_bps":0`) || !strings.Contains(string(data), `"rtt_ms":0`) {
		t.Fatal(string(data), err)
	}
}
