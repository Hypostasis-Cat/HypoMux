package mpcatalog

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/adapters"
)

func TestManagedServerChoicesRespectIndependentConsent(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "multipath"), 0700); err != nil {
		t.Fatal(err)
	}
	const plan = `{"version":1,"managed_by":"gateway-v1",
		"nodes":[
			{"id":"gw_a","name":"香港","endpoint":"8.8.8.8:7443","identity":"gw_a","peer":"gw_a/server.pem"},
			{"id":"gw_b","endpoint":"9.9.9.9:7443","identity":"gw_b","peer":"gw_b/server.pem"}],
		"adapters":[
			{"id":"a1","if_index":1,"source_ipv4":"10.0.0.2","allow_nodes":["gw_a"],"transport":"split"},
			{"id":"b1","if_index":1,"source_ipv4":"10.0.0.2","allow_nodes":["gw_b"],"transport":"auto"},
			{"id":"b2","if_index":2,"source_ipv4":"10.0.1.2","allow_nodes":["gw_b"],"transport":"tcp"}],
		"remote_exits":[
			{"id":"remote_gw_a","node_id":"gw_a","adapter_ids":["a1"],"target":"dual"},
			{"id":"remote_gw_b","node_id":"gw_b","adapter_ids":["b1","b2"],"target":"public"}]}`
	if err := os.WriteFile(filepath.Join(dir, "multipath", "plan.json"), []byte(plan), 0600); err != nil {
		t.Fatal(err)
	}
	inventory := []adapters.View{
		{IfIndex: 1, Address: "10.0.0.2", Operational: true, Selected: true},
		{IfIndex: 2, Address: "10.0.1.2", Operational: true, Allowed: true},
	}
	targets, labels := Choices(dir, inventory)
	if len(targets) != 2 || targets["remote_gw_a"] != "dual" || targets["remote_gw_b"] != "public" ||
		labels["remote_gw_a"] != "香港 · 8.8.8.8:7443" || labels["remote_gw_b"] != "9.9.9.9:7443" {
		t.Fatal("missing or ambiguous remote choices", targets, labels)
	}
	inventory[1].Allowed = false
	targets, labels = Choices(dir, inventory)
	if len(targets) != 1 || len(labels) != 1 || targets["remote_gw_a"] != "dual" {
		t.Fatal("revocation was applied to the wrong pairing", targets, labels)
	}
	if _, digest := Snapshot(dir, inventory); digest != fmt.Sprintf("%x", sha256.Sum256([]byte(plan))) {
		t.Fatal("route permission digest no longer covers the whole plan")
	}
}
