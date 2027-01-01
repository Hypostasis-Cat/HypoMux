package tun

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Hypostasis-Cat/HypoMux/engine/internal/fileintegrity"
)

func managedPlan(t *testing.T) ([]byte, Config) {
	t.Helper()
	data, err := os.ReadFile("testdata/managed.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "runtime")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{ConfigPath: filepath.Join(dir, "sing-box.json"), ConfigSHA256: fileintegrity.SHA256Bytes(data), RequireProtectedConfig: true}
	if err := os.WriteFile(cfg.ConfigPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	return data, cfg
}

func TestProtectedConfigRejectsUnreviewedOptionsEvenWithMatchingDigest(t *testing.T) {
	data, cfg := managedPlan(t)
	if _, err := AuthorizeProtectedConfig(cfg, "user"); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ name, find, replace string }{
		{"log file", `"level":`, `"output":"log.txt","level":`},
		{"client cache", `"store_fakeip":`, `"path":"cache.db","store_fakeip":`},
		{"external UI", `"external_controller":`, `"external_ui":"ui","external_controller":`},
		{"other API", `"clash_api":`, `"v2ray_api":{},"clash_api":`},
		{"additional inbound", `"inbounds": [`, `"inbounds": [{"type":"http"},`},
		{"wrong device", "HypoMux-Tun", "other-tun"},
		{"public address", "172.19.0.1/30", "192.0.2.1/30"},
		{"listen outside loopback", "127.0.0.1:19098", "0.0.0.0:19098"},
		{"empty API secret", "00112233445566778899aabbccddeeff0011223344556677", ""},
		{"unknown section", `"dns":`, `"services":[],"dns":`},
		{"unknown outbound", `"type": "socks"`, `"type":"ssh"`},
		{"public proxy", `"127.0.0.1"`, `"192.0.2.10"`},
		{"certificate file", `"server_name":`, `"certificate_path":"client.pem","server_name":`},
		{"file in DoH", "/dns-query", "file.txt"},
		{"nested action", `"query_type":`, `"output":"file","query_type":`},
		{"container in match", `"port": [53]`, `"port":[{"path":"file"}]`},
		{"remote rule", `"rule_set": []`, `"rule_set":[{"type":"remote","url":"https://example.invalid/"}]`},
		{"escaped duplicate", `"level":`, `"lev\u0065l":"warn","level":`},
		{"case variant", `"level":`, `"Level":"warn","level":`},
		{"duplicate section", `"log":`, `"log":{},"log":`},
		{"trailing JSON", string(data), string(data) + "{}"},
		{"excess nesting", `"rule_set": []`, `"rule_set":` + strings.Repeat("[", 40) + strings.Repeat("]", 40)},
	} {
		t.Run(test.name, func(t *testing.T) {
			modified := bytes.Replace(data, []byte(test.find), []byte(test.replace), 1)
			if bytes.Equal(modified, data) || (test.name != "trailing JSON" && !json.Valid(modified)) {
				t.Fatal("invalid test fixture")
			}
			if err := os.WriteFile(cfg.ConfigPath, modified, 0600); err != nil {
				t.Fatal(err)
			}
			cfg.ConfigSHA256 = fileintegrity.SHA256Bytes(modified)
			if _, err := AuthorizeProtectedConfig(cfg, "user"); err == nil {
				t.Error("unexpectedly allowed untrusted option")
			}
		})
	}
}

func TestProtectedConfigAcceptsMergedRuleDNSScale(t *testing.T) {
	raw, err := os.ReadFile("testdata/managed.json")
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	dns := document["dns"].(map[string]any)
	dns["servers"] = append(dns["servers"].([]any), map[string]any{
		"type": "udp", "tag": "dns-rule-0", "server": "192.0.2.53", "server_port": float64(5353),
	})
	domains := make([]any, 0, 300)
	suffixes := make([]any, 0, 300)
	for index := 0; index < 300; index++ {
		value := fmt.Sprintf("site%03d.review.test", index)
		domains = append(domains, value)
		suffixes = append(suffixes, "."+value)
	}
	route := document["route"].(map[string]any)
	rules := route["rules"].([]any)
	route["rules"] = append(rules, map[string]any{
		"action": "resolve", "server": "dns-rule-0", "strategy": "ipv4_only",
		"domain": domains, "domain_suffix": suffixes,
	})
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if len(data) >= maxTunConfigBytes {
		t.Fatalf("test configuration is %d bytes", len(data))
	}
	dir := filepath.Join(t.TempDir(), "runtime")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{ConfigPath: filepath.Join(dir, "sing-box.json"), ConfigSHA256: fileintegrity.SHA256Bytes(data), RequireProtectedConfig: true}
	if err := os.WriteFile(cfg.ConfigPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := AuthorizeProtectedConfig(cfg, "user"); err != nil {
		t.Fatalf("Core rejected merged rule DNS config: %v", err)
	}
}

func TestProtectedConfigAcceptsWildcardDomainRegexRuleDNS(t *testing.T) {
	raw, err := os.ReadFile("testdata/managed.json")
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	route := document["route"].(map[string]any)
	rules := route["rules"].([]any)
	route["rules"] = append(rules, map[string]any{
		"action": "resolve", "server": "dns-local", "strategy": "ipv4_only",
		"domain_regex": []any{"(?i)^site.*\\.example\\.test$"},
	})
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "runtime")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{ConfigPath: filepath.Join(dir, "sing-box.json"), ConfigSHA256: fileintegrity.SHA256Bytes(data), RequireProtectedConfig: true}
	if err := os.WriteFile(cfg.ConfigPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := AuthorizeProtectedConfig(cfg, "user"); err != nil {
		t.Fatalf("Core rejected wildcard domain regex rule: %v", err)
	}
}

func TestProtectedConfigRequiresAuthorizedSnapshotAndDigest(t *testing.T) {
	_, cfg := managedPlan(t)
	cfg.Executable, _ = os.Executable()
	if _, err := normalizeConfig(cfg); err == nil {
		t.Fatal("privileged supervisor accepted an unreviewed configuration")
	}
	cfg.ConfigSHA256 = strings.Repeat("a", 64)
	if _, err := AuthorizeProtectedConfig(cfg, "user"); err == nil {
		t.Fatal("digest mismatch accepted")
	}
	if err := os.Truncate(cfg.ConfigPath, maxTunConfigBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := AuthorizeProtectedConfig(cfg, "user"); err == nil || !strings.Contains(err.Error(), "configuration file") {
		t.Fatalf("expected file size rejection, got %v", err)
	}
}

func TestProtectedRuleSetsStayInCompilerDirectory(t *testing.T) {
	_, cfg := managedPlan(t)
	dir := filepath.Dir(cfg.ConfigPath)
	rules := filepath.Join(dir, "rule-sets")
	if err := os.Mkdir(rules, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"process-0123456789abcdef", "domain-0123456789abcdef", "ip-0123456789abcdef", "custom-ip-0123456789abcdef", "early-ip-0123456789abcdef", "ext-0123456789abcdef", "proxy-scope"} {
		path := filepath.Join(rules, name+".json")
		if err := os.WriteFile(path, []byte(`{"version":3,"rules":[]}`), 0600); err != nil {
			t.Fatal(err)
		}
		obj := configObject{"type": "local", "format": "source", "tag": "hypomux-" + name, "path": path}
		if !localRuleSet(dir)(obj) {
			t.Fatalf("allowed rule set rejected: %s", name)
		}
		obj["path"] = cfg.ConfigPath
		if localRuleSet(dir)(obj) {
			t.Fatal("arbitrary file accepted as a rule set")
		}
	}
}
