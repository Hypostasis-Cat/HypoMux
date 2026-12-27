package remoteclient

import (
	"crypto/sha256"
	"net/netip"
	"strings"
	"testing"
)

func testPlan() Plan {
	return Plan{
		Version: 1,
		Nodes: []Node{
			{ID: "n_a", Endpoint: netip.MustParseAddrPort("192.0.2.10:7443"), Identity: "a", Peer: "a.pem"},
			{ID: "n_b", Endpoint: netip.MustParseAddrPort("192.0.2.11:7443"), Identity: "b", Peer: "b.pem"},
		},
		Adapters: []Adapter{
			{"ethernet", 7, netip.MustParseAddr("10.0.0.1"), []string{"n_a"}, "auto"},
			{"wifi", 10, netip.MustParseAddr("10.0.1.1"), []string{"n_b", "n_a"}, "tcp"},
		},
		Exits: []Binding{
			{ID: "remote_ethernet", Node: "n_a", Adapters: []string{"ethernet"}},
			{ID: "remote_wifi", Node: "n_b", Adapters: []string{"wifi"}},
			{ID: "remote_bond", Node: "n_a", Adapters: []string{"ethernet", "wifi"}},
		},
	}
}

func TestResolveFixedExits(t *testing.T) {
	p := testPlan()
	n, a, err := p.resolve("remote_wifi")
	if err != nil || n.ID != "n_b" || len(a) != 1 || a[0].Index != 10 {
		t.Fatal(n, a, err)
	}
	n, a, err = p.resolve("remote_bond")
	if err != nil || n.ID != "n_a" || len(a) != 2 || a[0].Index != 7 || a[1].Index != 10 {
		t.Fatal(n, a, err)
	}
	if _, _, err = p.resolve("direct"); err == nil {
		t.Fatal("local fallback")
	}
	for _, change := range []func(*Plan){
		func(p *Plan) { p.Exits[2].Node = "n_b" },
		func(p *Plan) { p.Exits[2].Target = "other.example:443" },
		func(p *Plan) { p.Exits[2].Target = "8.8.8.8:00443" },
		func(p *Plan) { p.Exits[2].Target = "[::1]:443" },
		func(p *Plan) { p.Exits[2].Adapters = []string{"wifi", "wifi"} },
		func(p *Plan) { p.Exits[2].Adapters = nil },
		func(p *Plan) { p.Exits[2].Adapters[1] = "gone" },
		func(p *Plan) { p.Adapters[1].Index = 7 },
		func(p *Plan) { p.Exits[0].ID = "remote_bond" },
		func(p *Plan) { p.Nodes[1].ID = "n_a" },
		func(p *Plan) { p.Adapters[1].Nodes = nil },
		func(p *Plan) { p.Adapters[1].Transport = "plain" },
		func(p *Plan) { p.Version = 2 },
	} {
		altered := testPlan()
		change(&altered)
		if _, _, err := altered.resolve("remote_bond"); err == nil {
			t.Fatal("invalid or unauthorized plan accepted", altered)
		}
	}
}
func TestStrictPlan(t *testing.T) {
	for _, bad := range []string{`{"version":1,"version":2}`, `{"nodes":[{"id":"a","id":"b"}]}`,
		`{"direct":true}`, `{"Version":1}`, `{} {}`, `[]`, strings.Repeat(" ", 65536) + "{}"} {
		if _, err := parsePlan(strings.NewReader(bad)); err == nil {
			t.Fatal("unexpected plan accepted")
		}
	}
}

func TestPlanSnapshotUsesOriginalBytes(t *testing.T) {
	const raw = "{ \"version\": 1 }\r\n"
	digest := sha256.Sum256([]byte(raw))
	if p, err := parsePlanSnapshot(strings.NewReader(raw), &digest); err != nil || p.Version != 1 {
		t.Fatal("rejected approved bytes", err)
	}
	if _, err := parsePlanSnapshot(strings.NewReader(strings.TrimSpace(raw)), &digest); err == nil {
		t.Fatal("accepted a byte change preserving the JSON value")
	}
}
