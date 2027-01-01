package routing

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// NormalizeDNSServer validates an optional per-rule DNS server address. Plain
// unicast IPv4 or IPv6 addresses are accepted, with an optional port.
func NormalizeDNSServer(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if len(value) > 128 || strings.ContainsAny(value, "/?#@ \t\r\n") {
		return "", fmt.Errorf("DNS 服务器地址格式无效，请输入合法单播 IPv4 或 IPv6 地址，可带端口")
	}
	if ip, err := netip.ParseAddr(value); err == nil {
		if !usableDNSServerIP(ip) {
			return "", fmt.Errorf("DNS 服务器地址无效，请输入合法单播 IPv4 或 IPv6 地址")
		}
		return ip.Unmap().String(), nil
	}
	host, portText, err := net.SplitHostPort(value)
	if err != nil {
		return "", fmt.Errorf("DNS 服务器地址格式无效，请输入合法单播 IPv4 或 IPv6 地址，可带端口")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !usableDNSServerIP(ip) {
		return "", fmt.Errorf("DNS 服务器地址无效，请输入合法单播 IPv4 或 IPv6 地址")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 || strings.HasSuffix(value, ":") {
		return "", fmt.Errorf("DNS 服务器端口必须在 1–65535 之间")
	}
	return net.JoinHostPort(ip.Unmap().String(), strconv.Itoa(port)), nil
}

// DNSServerEndpoint returns the host and port of a normalized rule DNS server.
func DNSServerEndpoint(value string) (string, int, error) {
	normalized, err := NormalizeDNSServer(value)
	if err != nil {
		return "", 0, err
	}
	if normalized == "" {
		return "", 0, errors.New("DNS 服务器地址为空")
	}
	if ip, err := netip.ParseAddr(normalized); err == nil {
		return ip.String(), 53, nil
	}
	host, portText, err := net.SplitHostPort(normalized)
	if err != nil {
		return "", 0, fmt.Errorf("DNS 服务器地址格式无效")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("DNS 服务器端口必须在 1–65535 之间")
	}
	return host, port, nil
}

// NormalizeDNSQueryType validates the optional per-rule DNS query family.
func NormalizeDNSQueryType(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "":
		return "", nil
	case "a":
		return "A", nil
	case "aaaa":
		return "AAAA", nil
	case "both", "any":
		return "both", nil
	default:
		return "", fmt.Errorf("DNS 查询类型只能是 A、AAAA 或 both")
	}
}

func usableDNSServerIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
		return false
	}
	return true
}
