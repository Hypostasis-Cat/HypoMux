package routing

import (
	"strings"
	"testing"
)

func TestProxyEndpointLimits(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "localhost", "[::1]", "192.168.0.1", "172.16.0.1", "10.1.0.2", "fd01::7"} {
		if _, err := ProxyAddress(address, 1080); err != nil {
			t.Fatal(address, err)
		}
	}
	for _, address := range []string{"0.0.0.0", "::", "::ffff:1.1.1.1", "192.0.2.2", "example.com", "192.168.1.1:80", "198.18.0.1", "169.254.1.2", "fc00::2", "ff02::1"} {
		if _, err := ProxyAddress(address, 1080); err == nil {
			t.Fatal(address)
		}
	}
	for _, port := range []int{0, 65536, -1} {
		if _, err := ProxyAddress("localhost", port); err == nil {
			t.Fatal(port)
		}
	}
}

func TestLocalProxyConflictAndInvalidChain(t *testing.T) {
	id := strings.Repeat("a", 24)
	proxy := ProxyServer{ProxySpec: ProxySpec{ID: id, Name: "Local", Address: "127.0.0.1", Port: 7890, Protocol: "socks5", Process: "mihomo.exe"}}
	servers := []ProxyServer{proxy}
	prefix := "proxy_" + id + "_"
	for _, base := range []string{"reject", "remote_a", "nic_", "proxy_" + id + "_direct", ""} {
		if _, err := NormalizeStrict([]Rule{{MatchType: "domain", Value: "example.com", Outbound: prefix + base}}); err == nil {
			t.Fatal(base)
		}
	}
	first := Rule{MatchType: "process", Value: "app.exe", Outbound: prefix + "nic_a"}
	second := Rule{MatchType: "domain", Value: "example.com", Outbound: prefix + "nic_b"}
	if ValidateProxies([]Rule{first, second}, servers) == nil {
		t.Fatal("conflicting local bindings")
	}
	second.Disabled = true
	if err := ValidateProxies([]Rule{first, second}, servers); err != nil {
		t.Fatal(err)
	}
	first.Value = "MIHOMO.EXE"
	if ValidateProxies([]Rule{first}, servers) == nil {
		t.Fatal("self-loop accepted")
	}
	if ValidateProxies([]Rule{second}, nil) == nil {
		t.Fatal("dangling reference")
	}
}
