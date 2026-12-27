package engineclient

import (
	"bufio"
	"encoding/json"
	"strings"
	"testing"
)

func TestGatewayClearFallbacksContract(t *testing.T) {
	const id = "gw_0123456789abcdefabcd"
	rev := strings.Repeat("a", 64)
	body := `{"action":"clear_fallbacks","server_id":"` + id + `","revision":"` + rev + `"}`
	q, code := ParseGateway([]byte(body))
	if code != "" || q.Action != "clear_fallbacks" || q.ServerID != id || q.Revision != rev {
		t.Fatal("valid offline reset rejected", code)
	}
	for _, invalid := range []string{
		strings.Replace(body, rev, "empty", 1),
		strings.Replace(body, id, "remote_"+id, 1),
		strings.Replace(body, "server_id", "Server_ID", 1),
		strings.Replace(body, `,"revision":"`+rev+`"`, "", 1),
		strings.Replace(body, `,"server_id":"`+id+`"`, "", 1),
	} {
		if _, code := ParseGateway([]byte(invalid)); code != "invalid_request" {
			t.Error("accepted invalid reset", invalid)
		}
	}
	for _, extra := range []string{
		`"name":""`, `"adapters":[]`, `"profile":null`, `"fallback_ids":[]`,
		`"server_selection":"fixed"`, `"bonding_mode":"auto"`, `"plan_path":"x"`, `"revision":"` + rev + `"`,
	} {
		if _, code := ParseGateway([]byte(strings.TrimSuffix(body, "}") + "," + extra + "}")); code != "invalid_request" {
			t.Error("accepted extra field", extra)
		}
	}
	next := strings.Repeat("b", 64)
	ok := GatewayReply{State: "ok", Revision: next}
	if !ok.valid(q) || !(GatewayReply{State: "error", Error: "conflict"}).valid(q) {
		t.Fatal("invalid response projection")
	}
	for _, bad := range []GatewayReply{
		{State: "ok", Revision: "empty"}, {State: "ok", Revision: rev},
		{State: "ok", Revision: next, ExitID: "remote_" + id},
		{State: "ok", Revision: next, Device: "unexpected"},
		{State: "ok", Revision: next, Paths: []GatewayPath{{IfIndex: 3}}},
	} {
		if bad.valid(q) {
			t.Error("accepted unexpected reset response")
		}
	}
}

func TestGatewaySelectionContracts(t *testing.T) {
	const peer = "gw_11111111111111111111"
	p := gatewayProfile(t)
	p.Version, p.Target = 3, "dual"
	q := GatewayRequest{Action: "save", Revision: "empty", Profile: p, BondingMode: "redundant", ServerSelection: "smart", FallbackIDs: []string{peer}, Adapters: []GatewayAdapter{{3, "10.0.0.2", "auto"}}}
	raw, _ := json.Marshal(q)
	if got, code := ParseGateway(raw); code != "" || got.FallbackIDs[0] != peer {
		t.Fatal(code)
	}
	for _, pair := range [][2]string{
		{"smart", "fixed"}, {"smart", "SMART"}, {"redundant", "invalid"}, {peer, "remote_" + peer},
		{`"fallback_ids"`, `"Fallback_IDs"`}, {peer, peer + `","` + peer},
		{`"server_selection":"smart"`, `"server_selection":"smart","server_selection":"fixed"`},
		{`"action":"save"`, `"action":"verify"`},
		{`"target":"dual"`, `"target":"public"`},
	} {
		if _, code := ParseGateway([]byte(strings.Replace(string(raw), pair[0], pair[1], 1))); code == "" {
			t.Fatalf("accepted %v", pair)
		}
	}
}

func TestGroupTelemetryPinnedToServerAndNIC(t *testing.T) {
	const first = "gw_11111111111111111111"
	const second = "gw_22222222222222222222"
	const sample = `{"server_id":"` + first + `","if_index":7,"state":"idle","up_bps":0,"down_bps":0,"rtt_ms":0,"tcp":0,"udp":0}`
	m := new(RouteMonitor)
	feed := func(a, b string) error {
		return m.read(bufio.NewReader(strings.NewReader(`{"paths":[` + a + "," + b + "]}\n")))
	}
	other := strings.Replace(sample, first, second, 1)
	if feed(sample, sample) == nil || feed(sample, strings.Replace(other, second, "invalid", 1)) == nil {
		t.Fatal("duplicate or invalid server")
	}
	if err := feed(sample, other); err != nil {
		t.Fatal(err)
	}
	if feed(other, sample) == nil {
		t.Fatal("changed slot")
	}
	rows := m.Paths("remote_"+first, true)
	if len(rows) != 2 || rows[1].ServerID != second || rows[1].State != "offline" {
		t.Fatal(rows)
	}
}
