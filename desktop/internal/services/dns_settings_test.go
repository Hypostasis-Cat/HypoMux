package services

import (
	"reflect"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

func TestDNSPriorityRoundTripWithCore(t *testing.T) {
	ensureRuntimeBindingTestCore(t)
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	store := config.New()
	next, rev := store.Read()
	if next.DNSSequential || next.DNSCustomFirst {
		t.Fatal("unexpected opt-in")
	}
	next.DNSSequential, next.DNSCustomFirst = true, true
	if _, err := store.UpdateFields(next.Settings, []string{"dns_sequential", "dns_custom_first"}); err != nil {
		t.Fatal(err)
	}
	stored := config.New().Get()
	if !stored.DNSSequential || !stored.DNSCustomFirst || store.Revisions().DNS != rev.DNS+1 {
		t.Fatal("DNS priority not persisted or versioned")
	}
	stored.DNSServers = []string{"192.0.2.8", "192.0.2.9"}
	stored.DNSServer = stored.DNSServers[0]
	stored.HTTPPort, stored.SOCKSPort = 0, 0
	a := AdapterView{ID: "test", Name: "Ethernet", Address: "127.0.0.1", DNSServers: []string{"192.0.2.10"}, Operational: true, Selected: true, Weight: 1}
	s := &EngineService{client: engineclient.New(), settings: store}
	defer s.client.Close()
	attempt := startAttempt{service: s, mode: "proxy", network: networkPlan{bindings: []AdapterView{a}}, settings: stored, policy: "off"}
	if _, err := attempt.payload(); err == nil {
		t.Fatal("older Core silently ignored DNS priority")
	}
	hello, err := s.client.Ensure(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	attempt.hello = hello
	payload, err := attempt.payload()
	if err != nil {
		t.Fatal(err)
	}
	var started engineStartResult
	if err = s.client.Request(t.Context(), "engine.start", payload, &started); err != nil {
		t.Fatal(err)
	}
	var status struct {
		tunDNSConfiguration
		Sequential bool `json:"sequential"`
	}
	if err = s.client.Request(t.Context(), "dns.status", nil, &status); err != nil {
		t.Fatal(err)
	}
	if !status.Sequential || status.PreferredLegacyCount != 2 {
		t.Fatalf("incorrect Core DNS priority %+v", status)
	}
	pool, err := orderTUNDNSPool(a, status.tunDNSConfiguration, nil)
	if err != nil || len(pool) < 8 || pool[0].Server != "192.0.2.8:53" || pool[2].Server != "192.0.2.9:53" || pool[4].Server != "192.0.2.10:53" || pool[6].Server != "223.5.5.5:53" {
		t.Fatalf("TUN priority order=%v err=%v", pool, err)
	}
	status.PreferredLegacyCount = 0
	defaultPool, err := orderTUNDNSPool(a, status.tunDNSConfiguration, nil)
	if err != nil || defaultPool[0].Server != "192.0.2.10:53" {
		t.Fatal("did not restore adapter preference", err)
	}
	if _, err = store.UpdateFields(config.Settings{}, []string{"dns_sequential", "dns_custom_first"}); err != nil {
		t.Fatal(err)
	}
	if restored := config.New().Get(); restored.DNSCustomFirst || restored.DNSSequential {
		t.Fatal("could not restore defaults")
	}
}

func TestDoTSettingsPersistValidateAndRemainIsolated(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := config.New()
	next := service.Get()
	next.DNSPolicy = "dot"
	next.DoTServers = []string{" tls://DNS.Example.com ", "tls://dns.example.com:853", "tls://[2001:db8::53]:8853"}
	saved, err := service.UpdateFields(next.Settings, []string{"dns_policy", "dot_servers"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.DoTServers, []string{"tls://dns.example.com:853", "tls://[2001:db8::53]:8853"}) {
		t.Fatalf("not normalized: %+v", saved)
	}
	saved.DoTServers[0] = "tls://wrong.example"
	reloaded := config.New().Get()
	if !reflect.DeepEqual(service.Get(), reloaded) || reloaded.DNSPolicy != "dot" {
		t.Fatal("DoT settings lost or mutated through Get")
	}
	for _, value := range []string{"", "https://dns.example", "tls://dns.example/", "tls://dns.example?", "tls://dns.example#", "tls://user@dns.example", "tls://dns.example:0", "tls://dns.example:65536", "tls://dns.example:", "tls://0.0.0.0", "tls://[fe80::1]", "tls://127.1", "tls://☃.example"} {
		next.DoTServers = []string{value}
		if err := config.Validate(next); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
	next.DoTServers = nil
	if err := config.Validate(next); err == nil {
		t.Fatal("accepted empty DoT policy")
	}
}

func TestTUNDoTUsesVerifiedTLSAndCannotDowngrade(t *testing.T) {
	adapter := AdapterView{Name: "Ethernet", Address: "192.0.2.10", SourceIPv6: "2001:db8::10"}
	config := tunDNSConfiguration{Policy: "dot", LegacyServers: []string{"1.1.1.1"}, DoTEndpoints: []tunDoHEndpoint{{IP: "2001:db8::53", Host: "dns.example", Port: 8853}}}
	result, err := configuredTUNDNS(config, adapter)
	if err != nil || result.Transport != "dot" || result.Server != "dns.example@[2001:db8::53]:8853" {
		t.Fatalf("DoT bootstrap=%+v %v", result, err)
	}
	pool, err := orderTUNDNSPool(adapter, config, []dnsResolveResult{result})
	if err != nil || len(pool) != 1 || pool[0].Transport != "dot" {
		t.Fatalf("DoT pool acquired plaintext: %+v %v", pool, err)
	}
	upstream, err := buildDNSUpstreamForPolicy(adapter, result, "dot")
	if err != nil || upstream["type"] != "tls" || upstream["server_port"] != 8853 || upstream["bind_interface"] != adapter.Name || upstream["inet6_bind_address"] != adapter.SourceIPv6 {
		t.Fatalf("DoT config=%+v %v", upstream, err)
	}
	tls := upstream["tls"].(map[string]any)
	if tls["server_name"] != "dns.example" || tls["enabled"] != true || tls["insecure"] != nil {
		t.Fatalf("invalid TLS config: %+v", tls)
	}
	for _, transport := range []string{"udp", "tcp", "doh"} {
		result.Transport = transport
		if _, err := buildDNSUpstreamForPolicy(adapter, result, "dot"); err == nil {
			t.Fatalf("DoT allowed %s", transport)
		}
	}
}

func TestCustomDNSListsPersistAndRemainIsolated(t *testing.T) {
	t.Setenv("HYPOMUX_DATA_DIR", t.TempDir())
	service := config.New()
	next := service.Get()
	next.DNSServers = []string{" 1.1.1.1 ", "2001:4860:4860::8888", "1.1.1.1"}
	next.DoHServers = []string{"https://DNS.Example.com:8443/custom?key=hello", "https://dns.google"}
	next.DNSPolicy = "custom"
	saved, err := service.UpdateFields(next.Settings, []string{"dns_servers", "doh_servers", "dns_policy"})
	if err != nil {
		t.Fatal(err)
	}
	if saved.DNSServer != "1.1.1.1" || len(saved.DNSServers) != 2 || saved.DoHServers[1] != "https://dns.google/dns-query" {
		t.Fatalf("not normalized: %+v", saved)
	}
	saved.DNSServers[0] = "9.9.9.9"
	saved.DoHServers[0] = "https://wrong.example/dns-query"
	reloaded := config.New().Get()
	if !reflect.DeepEqual(service.Get(), reloaded) {
		t.Fatal("lists changed through Get or were not persisted")
	}
	next = service.Get()
	next.DNSServer = "8.8.8.8"
	updated, err := service.UpdateFields(next.Settings, []string{"dns_server"})
	if err != nil || updated.DNSServers[0] != "8.8.8.8" || len(updated.DNSServers) != 2 {
		t.Fatalf("legacy field edit lost list: %+v %v", updated, err)
	}
}

func TestCustomDNSSettingsRejectInvalidEntries(t *testing.T) {
	for _, address := range []string{"", "0.0.0.0", "224.0.0.1", "fe80::1", "example.com"} {
		settings := config.Defaults()
		settings.DNSServers = []string{"1.1.1.1", address}
		if err := config.Validate(settings); err == nil {
			t.Errorf("accepted DNS %q", address)
		}
	}
	for _, address := range []string{"", "http://dns.example/query", "https://user:pass@dns.example/query", "https://dns.example/#fragment", "https://dns.example:99999/", "https://0.0.0.0/query"} {
		settings := config.Defaults()
		settings.DoHServers = []string{address}
		if err := config.Validate(settings); err == nil {
			t.Errorf("accepted DoH %q", address)
		}
	}
	settings := config.Defaults()
	settings.DNSPolicy = "custom"
	if err := config.Validate(settings); err == nil {
		t.Fatal("accepted empty custom DoH")
	}
}

func TestTUNCustomDoHPreservesPortAndPath(t *testing.T) {
	config := tunDNSConfiguration{Policy: "custom", DoHEndpoints: []tunDoHEndpoint{{IP: "1.1.1.1", Host: "dns.example.com", Port: 8443, Path: "/custom/query"}}}
	adapter := AdapterView{Name: "Ethernet", Address: "192.0.2.10"}
	result, err := configuredTUNDNS(config, adapter)
	if err != nil {
		t.Fatal(err)
	}
	upstream, err := buildDNSUpstreamForPolicy(adapter, result, "custom")
	if err != nil {
		t.Fatal(err)
	}
	if upstream["server_port"] != 8443 || upstream["path"] != "/custom/query" {
		t.Fatalf("custom endpoint lost: %+v", upstream)
	}
}

func TestTUNCustomDoHRelayPreservesSourceBindingInCore(t *testing.T) {
	result := dnsResolveResult{Transport: "doh", Server: "example.com@192.0.2.53:8443", DoHPath: "/custom%2Fquery?key=hello", RelayAddress: "127.0.0.1:19153"}
	upstream, err := buildDNSUpstreamForPolicy(AdapterView{Name: "Ethernet", Address: "192.0.2.10"}, result, "custom")
	if err != nil || upstream["type"] != "udp" || upstream["server"] != "127.0.0.1" || upstream["server_port"] != 19153 || upstream["bind_interface"] != nil || upstream["inet4_bind_address"] != nil {
		t.Fatalf("Core relay config = %+v, %v", upstream, err)
	}
	result.RelayAddress = "192.0.2.55:19153"
	if _, err := buildDNSUpstreamForPolicy(AdapterView{}, result, "custom"); err == nil {
		t.Fatal("accepted a non-loopback relay")
	}
}

func TestTUNDNSPoolKeepsDNS64PreferenceAndEncryptedFallback(t *testing.T) {
	adapter := AdapterView{SourceIPv6: "2001:db8::10", DNSServers: []string{"2001:db8::53"}}
	config := tunDNSConfiguration{Policy: "auto", LegacyServers: []string{"2001:db8::53", "2001:4860:4860::8888"}}
	encrypted := []dnsResolveResult{{Transport: "doh", Server: "dns.google@[2001:4860:4860::8888]:443"}}
	pool, err := orderTUNDNSPool(adapter, config, encrypted)
	if err != nil || len(pool) != 5 || pool[0].Transport != "udp" || pool[0].Server != "[2001:db8::53]:53" || pool[1].Transport != "tcp" || pool[2].Transport != "doh" || pool[3].Server != "[2001:4860:4860::8888]:53" {
		t.Fatalf("DNS64 order changed: %+v %v", pool, err)
	}
	config.Policy = "custom"
	pool, err = orderTUNDNSPool(adapter, config, encrypted)
	if err != nil || len(pool) != 1 || pool[0].Transport != "doh" {
		t.Fatal("strict policy acquired plaintext fallback")
	}
}
