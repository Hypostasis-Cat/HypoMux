//go:build windows

package services

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
)

func readAdapterDNSTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// adapterDNSEndpoints mirrors the pinned loopback channels the engine hands to
// writeSingBoxConfigWithOptions in production.
func adapterDNSEndpoints(ethernetPort, wifiPort int) map[string]string {
	return map[string]string{
		"nic_ethernet": "127.0.0.1:" + strconv.Itoa(ethernetPort),
		"nic_wifi":     "127.0.0.1:" + strconv.Itoa(wifiPort),
		"aggregation":  "127.0.0.1:19133",
		"direct":       "127.0.0.1:19134",
	}
}

// TestTunConfigWithPerAdapterSplitDNSPassesBundledSingBoxCheck is the
// load-bearing check for per-adapter split DNS: the bundled sing-box must
// accept a configuration whose DNS rules route two adapters' suffixes to
// adapter-pinned legacy upstreams ahead of the FakeIP rule, each with its own
// evaluate/respond fallback chain and SERVFAIL termination.
func TestTunConfigWithPerAdapterSplitDNSPassesBundledSingBoxCheck(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	ethernet := AdapterView{Name: "Ethernet", Address: "192.0.2.10"}
	wifi := AdapterView{Name: "WLAN", Address: "192.0.2.20", SourceIPv6: "2001:db8::20"}
	options := tunConfigOptions{
		DNSPolicy:     "auto",
		IPv6Available: true,
		DNSUpstreams:  []dnsResolveResult{{Transport: "doh", Server: "dns.alidns.com@223.5.5.5:443"}},
		AdapterDNS: []config.AdapterDNSConfig{
			{AdapterID: "wifi-guid", Domains: []string{"corp.local", "intranet.example"}, Servers: []string{"192.0.2.53", "192.0.2.54"}},
			{AdapterID: "eth-guid", Domains: []string{"lab.example"}, Servers: []string{"192.0.2.53"}},
		},
		Adapters: map[string]AdapterView{
			"wifi-guid": wifi,
			"eth-guid":  ethernet,
		},
	}
	executable, configPath, _, err := writeSingBoxConfigWithOptions(
		adapterDNSEndpoints(19131, 19132), AdapterView{Name: "Ethernet", Address: "192.0.2.10"},
		dnsResolveResult{Transport: "udp", Server: "223.5.5.5"},
		nil, normalizedCompatibilityPlan(nil, nil), true, options,
	)
	if err != nil {
		t.Fatal(err)
	}
	checkSingBoxConfig(t, executable, configPath)

	var configData struct {
		DNS struct {
			Servers []map[string]any `json:"servers"`
			Rules   []map[string]any `json:"rules"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(readAdapterDNSTestFile(t, configPath), &configData); err != nil {
		t.Fatal(err)
	}
	tags := map[string]map[string]any{}
	for _, server := range configData.DNS.Servers {
		if tag, _ := server["tag"].(string); tag != "" {
			tags[tag] = server
		}
	}
	if tags["dns-adapter-wifi-guid"] == nil || tags["dns-adapter-wifi-guid-1"] == nil || tags["dns-adapter-eth-guid"] == nil || tags["dns-fakeip"] == nil {
		t.Fatalf("expected per-adapter upstreams and fakeip in the server list, got %v", tags)
	}
	// Each adapter's upstreams must bind to its own interface.
	if tags["dns-adapter-wifi-guid"]["bind_interface"] != "WLAN" {
		t.Fatalf("wifi upstream must bind WLAN, got %+v", tags["dns-adapter-wifi-guid"])
	}
	if tags["dns-adapter-eth-guid"]["bind_interface"] != "Ethernet" {
		t.Fatalf("ethernet upstream must bind Ethernet, got %+v", tags["dns-adapter-eth-guid"])
	}
	if tags["dns-adapter-wifi-guid"]["inet6_bind_address"] != "2001:db8::20" {
		t.Fatalf("wifi upstream must carry its IPv6 binding, got %+v", tags["dns-adapter-wifi-guid"])
	}
	// The first DNS rule must be a per-adapter suffix rule, ahead of FakeIP.
	first := configData.DNS.Rules[0]
	suffixes, _ := first["domain_suffix"].([]any)
	if first["action"] != "evaluate" || len(suffixes) == 0 {
		t.Fatalf("first DNS rule must evaluate an adapter's suffixes, got %+v", first)
	}
	// Every evaluate/respond chain must carry suffixes, and each entry's chain
	// must end with its SERVFAIL termination.
	evaluatesBySuffix := map[string]int{}
	adapterServfails := 0
	for _, rule := range configData.DNS.Rules {
		_, hasSuffixes := rule["domain_suffix"]
		if rule["action"] == "evaluate" {
			server, _ := rule["server"].(string)
			if server == "dns-pool-0" {
				continue // public-pool evaluates are unrelated to split DNS
			}
			if !hasSuffixes {
				t.Fatalf("adapter evaluate rule must carry suffixes: %+v", rule)
			}
			evaluatesBySuffix[server]++
		}
		// The public pool ends with a bare SERVFAIL too; only adapter entries
		// terminate with a suffix-scoped one.
		if rule["action"] == "predefined" && rule["rcode"] == "SERVFAIL" && hasSuffixes {
			adapterServfails++
		}
	}
	if evaluatesBySuffix["dns-adapter-wifi-guid"] != 1 || evaluatesBySuffix["dns-adapter-wifi-guid-1"] != 1 || evaluatesBySuffix["dns-adapter-eth-guid"] != 1 {
		t.Fatalf("expected one evaluate per adapter server, got %v", evaluatesBySuffix)
	}
	if adapterServfails != 2 {
		t.Fatalf("expected one SERVFAIL termination per adapter entry, got %d", adapterServfails)
	}
}

// TestTunConfigPerAdapterSplitDNSStaysValidWithNoPool proves split DNS works
// with the single-upstream policy too (no multi-server pool configured).
func TestTunConfigPerAdapterSplitDNSStaysValidWithNoPool(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	wifi := AdapterView{Name: "WLAN", Address: "192.0.2.20"}
	options := tunConfigOptions{
		DNSPolicy: "off",
		AdapterDNS: []config.AdapterDNSConfig{
			{AdapterID: "wifi-guid", Domains: []string{".corp.local"}, Servers: []string{"192.0.2.53"}},
		},
		Adapters: map[string]AdapterView{"wifi-guid": wifi},
	}
	executable, configPath, _, err := writeSingBoxConfigWithOptions(
		adapterDNSEndpoints(19141, 19142), AdapterView{}, dnsResolveResult{Transport: "udp", Server: "223.5.5.5"},
		nil, normalizedCompatibilityPlan(nil, nil), true, options,
	)
	if err != nil {
		t.Fatal(err)
	}
	checkSingBoxConfig(t, executable, configPath)
	var configData struct {
		DNS struct {
			Rules []map[string]any `json:"rules"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(readAdapterDNSTestFile(t, configPath), &configData); err != nil {
		t.Fatal(err)
	}
	// A leading-dot entry is normalized upstream; the generator itself must
	// not produce a doubled suffix like "..corp.local".
	for _, rule := range configData.DNS.Rules {
		suffixes, _ := rule["domain_suffix"].([]any)
		for _, suffix := range suffixes {
			value, _ := suffix.(string)
			if len(value) > 1 && value[0] == '.' && value[1] == '.' {
				t.Fatalf("doubled dot in suffix %q", value)
			}
		}
	}
	first := configData.DNS.Rules[0]
	suffixes, _ := first["domain_suffix"].([]any)
	if first["action"] != "evaluate" || len(suffixes) == 0 {
		t.Fatalf("first rule must be the adapter evaluate, got %+v", first)
	}
}

// TestTunConfigSkipsUnselectedAdapterDNSEntries covers the engine-side filter:
// a configured entry whose adapter is not running must leave no trace.
func TestTunConfigSkipsUnselectedAdapterDNSEntries(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	options := tunConfigOptions{
		DNSPolicy: "off",
		AdapterDNS: []config.AdapterDNSConfig{
			{AdapterID: "gone-guid", Domains: []string{"corp.local"}, Servers: []string{"192.0.2.53"}},
		},
		Adapters: map[string]AdapterView{},
	}
	executable, configPath, _, err := writeSingBoxConfigWithOptions(
		adapterDNSEndpoints(19151, 19152), AdapterView{}, dnsResolveResult{Transport: "udp", Server: "223.5.5.5"},
		nil, normalizedCompatibilityPlan(nil, nil), true, options,
	)
	if err != nil {
		t.Fatal(err)
	}
	checkSingBoxConfig(t, executable, configPath)
	var configData struct {
		DNS struct {
			Servers []map[string]any `json:"servers"`
			Rules   []map[string]any `json:"rules"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(readAdapterDNSTestFile(t, configPath), &configData); err != nil {
		t.Fatal(err)
	}
	for _, server := range configData.DNS.Servers {
		if tag, _ := server["tag"].(string); len(tag) > 12 && tag[:12] == "dns-adapter-" {
			t.Fatalf("unselected adapter leaked into the config: %+v", server)
		}
	}
	for _, rule := range configData.DNS.Rules {
		if _, has := rule["domain_suffix"]; has {
			t.Fatalf("unselected adapter rule leaked into the config: %+v", rule)
		}
	}
}
