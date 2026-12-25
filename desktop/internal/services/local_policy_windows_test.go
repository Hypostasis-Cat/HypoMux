//go:build windows

package services

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func TestLocalPolicyBundledSingBox(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	p := config.LocalPolicy{OnlyApps: true, Apps: []config.LocalApp{{Process: "steam.exe", Domain: "download.example", Port: 443, Download: 10240, Upload: 256}, {Process: "test.exe"}}}
	endpoints := map[string]string{"nic_ethernet": "127.0.0.1:19101", "nic_wifi": "127.0.0.1:19102", "aggregation": "127.0.0.1:19103", "direct": "127.0.0.1:19104"}
	exe, path, _, err := writeSingBoxConfigWithOptions(endpoints, AdapterView{Name: "Ethernet", Address: "192.0.2.10"}, dnsResolveResult{Transport: "udp", Server: "1.1.1.1"}, nil, normalizedCompatibilityPlan(nil, nil), true, tunConfigOptions{Local: p})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Route struct {
			Final string
			Rules []map[string]any
		}
		Outbounds []map[string]any
	}
	if err = json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	rules := cfg.Route.Rules
	if cfg.Route.Final != "direct" || len(rules) < 3 || rules[len(rules)-3]["outbound"] != "app-0" || rules[len(rules)-2]["outbound"] != "aggregation" {
		t.Fatal("incorrect routing priority")
	}
	var joined bool
	for _, r := range rules {
		if r["outbound"] == "app-0" && r["type"] == "logical" && r["mode"] == "and" {
			joined = true
		}
	}
	if !joined {
		t.Fatal("manual aggregation rules lost their rate class")
	}
	if output, err := exec.Command(exe, "check", "--disable-color", "-c", path).CombinedOutput(); err != nil {
		t.Fatalf("local policy rejected %v %s", err, output)
	}
}
