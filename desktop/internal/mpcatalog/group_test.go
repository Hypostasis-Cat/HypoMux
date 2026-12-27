package mpcatalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
)

func TestGroupPinsOnlyAvailablePermissions(t *testing.T) {
	const root = "remote_gw_aaaaaaaaaaaaaaaaaaaa"
	const raw = `{"version":1,"managed_by":"gateway-v1","nodes":[
 {"id":"gw_aaaaaaaaaaaaaaaaaaaa","endpoint":"8.8.8.8:7443","identity":"a","peer":"a/pem"},
 {"id":"gw_bbbbbbbbbbbbbbbbbbbb","endpoint":"9.9.9.9:7443","identity":"b","peer":"b/pem"}],
 "adapters":[{"id":"a","if_index":1,"source_ipv4":"10.0.0.2","allow_nodes":["gw_aaaaaaaaaaaaaaaaaaaa"]},{"id":"b","if_index":2,"source_ipv4":"10.0.1.2","allow_nodes":["gw_bbbbbbbbbbbbbbbbbbbb"]}],
 "remote_exits":[{"id":"remote_gw_aaaaaaaaaaaaaaaaaaaa","node_id":"gw_aaaaaaaaaaaaaaaaaaaa","adapter_ids":["a"],"target":"dual","bonding_mode":"speed","server_selection":"smart","fallback_ids":["gw_bbbbbbbbbbbbbbbbbbbb"]},{"id":"remote_gw_bbbbbbbbbbbbbbbbbbbb","node_id":"gw_bbbbbbbbbbbbbbbbbbbb","adapter_ids":["b"],"target":"dual"}]}`
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "multipath"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "multipath", "plan.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	inventory := []adapters.View{{IfIndex: 1, Address: "10.0.0.2", Operational: true, Selected: true}, {IfIndex: 2, Address: "10.0.1.2", Operational: true, Allowed: true}}
	for _, tc := range []struct {
		inventory []adapters.View
		mask      string
		count     int
	}{{inventory, "11", 2}, {inventory[:1], "10", 1}, {inventory[1:], "01", 2}, {nil, "", 0}} {
		choices, masks, digest := SnapshotWithSlots(dir, tc.inventory)
		if len(choices) != tc.count || masks[root] != tc.mask || len(digest) != 64 ||
			(tc.mask != "") != (choices[root] == "dual") {
			t.Fatal("incorrect grant", choices, masks)
		}
	}
	for _, change := range []func(*adapters.View){
		func(a *adapters.View) { a.Allowed = false },
		func(a *adapters.View) { a.Operational = false },
		func(a *adapters.View) { a.Address = "10.0.1.9" },
		func(a *adapters.View) { a.IsVirtual = true },
	} {
		stock := append([]adapters.View(nil), inventory...)
		change(&stock[1])
		choices, masks, _ := SnapshotWithSlots(dir, stock)
		if len(choices) != 1 || masks[root] != "10" {
			t.Fatal("unauthorized standby", choices, masks)
		}
	}
	var p plan
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	p.Exits[1].Target = "public"
	if choices, _ := p.available(inventory); choices[root] != "" {
		t.Fatal("grant downgrade")
	}
	p.Exits[1].Target = "dual"
	p.Exits[1].Adapters = []string{"a"}
	if choices, _ := p.available(inventory); choices[root] != "" {
		t.Fatal("invalid backup treated as offline")
	}
}

func TestSingleFailoverPinsOriginalSlotOrder(t *testing.T) {
	var p plan
	const root = "remote_gw_aaaaaaaaaaaaaaaaaaaa"
	const data = `{"version":1,"nodes":[{"id":"gw_aaaaaaaaaaaaaaaaaaaa","endpoint":"8.8.8.8:7443","identity":"a","peer":"a/pem"}],
	"adapters":[
		{"id":"a","if_index":1,"source_ipv4":"10.0.0.2","allow_nodes":["gw_aaaaaaaaaaaaaaaaaaaa"]},
		{"id":"b","if_index":2,"source_ipv4":"10.0.1.2","allow_nodes":["gw_aaaaaaaaaaaaaaaaaaaa"]},
		{"id":"c","if_index":3,"source_ipv4":"10.0.2.2","allow_nodes":["gw_aaaaaaaaaaaaaaaaaaaa"]},
		{"id":"d","if_index":4,"source_ipv4":"10.0.3.2","allow_nodes":["gw_aaaaaaaaaaaaaaaaaaaa"]}],
	"remote_exits":[{"id":"remote_gw_aaaaaaaaaaaaaaaaaaaa","node_id":"gw_aaaaaaaaaaaaaaaaaaaa","adapter_ids":["c","b","d","a"],"target":"dual","bonding_mode":"failover"}]}`
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		t.Fatal(err)
	}
	inventory := []adapters.View{
		{IfIndex: 1, Address: "10.0.0.2", Operational: true, Selected: true},
		{IfIndex: 2, Address: "10.0.1.2", Operational: true, Allowed: true},
	}
	for _, manager := range []string{"", "gateway-v1"} {
		p.Manager = manager
		p.Exits[0].BondingMode = "failover"
		if choices, masks := p.available(inventory); choices[root] != "dual" || masks[root] != "a" {
			t.Fatal("standby slots were renumbered", choices, masks)
		}
		p.Exits[0].BondingMode = "auto"
		if choices, masks := p.available(inventory); len(choices)+len(masks) != 0 {
			t.Fatal("ordinary route should still require all NICs")
		}
	}
	p.Manager = ""
	p.Exits[0].ID = "remote_manual"
	p.Exits[0].BondingMode = "failover"
	if choices, masks := p.available(inventory); len(choices)+len(masks) != 0 {
		t.Fatal("manual route received a reduced grant")
	}
}
