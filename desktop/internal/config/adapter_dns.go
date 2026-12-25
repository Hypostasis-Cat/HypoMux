package config

import (
	"fmt"
	"net"
	"sort"
	"strings"
)

// AdapterDNSConfig binds a domain-suffix list to the resolver addresses of one
// network adapter. Domains and servers fill or clear together, so a half entry
// can never silently resolve its domains through the public pool.
type AdapterDNSConfig struct {
	AdapterID string   `json:"adapter_id"`
	Domains   []string `json:"domains"`
	Servers   []string `json:"servers"`
}

// maxAdapterDNSEntries mirrors the resolver list caps; a per-adapter split-DNS
// table is a small manual list, not a subscription dump.
const maxAdapterDNSEntries = 64

// normalizeAdapterDNSSettings validates the per-adapter split-DNS table: each
// entry needs an adapter id and matching domain/server lists, and every domain
// and server address must be individually well-formed.
func normalizeAdapterDNSSettings(settings *Profile) error {
	for _, entry := range settings.AdapterDNS {
		adapterID := strings.TrimSpace(entry.AdapterID)
		if adapterID == "" || len(adapterID) > 256 || strings.ContainsRune(adapterID, '\x00') {
			return fmt.Errorf("分域 DNS 的网卡标识无效")
		}
		if len(entry.Domains) == 0 || len(entry.Servers) == 0 {
			return fmt.Errorf("网卡 %s 的分域 DNS 需要同时配置域名和 DNS 地址", adapterID)
		}
		if len(entry.Domains) > maxAdapterDNSEntries {
			return fmt.Errorf("网卡 %s 的域名最多可配置 %d 个", adapterID, maxAdapterDNSEntries)
		}
		for index, domain := range entry.Domains {
			domain = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(domain), ".")))
			if domain == "" {
				continue
			}
			if strings.ContainsAny(domain, " /?:#") || !validDoHHostname(domain) {
				return fmt.Errorf("网卡 %s 的第 %d 个域名无效，请输入不带协议或路径的域名，如 corp.local", adapterID, index+1)
			}
		}
		if len(entry.Servers) > maxAdapterDNSEntries {
			return fmt.Errorf("网卡 %s 的 DNS 地址最多可配置 %d 个", adapterID, maxAdapterDNSEntries)
		}
		for index, server := range entry.Servers {
			ip := net.ParseIP(strings.TrimSpace(server))
			if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() {
				return fmt.Errorf("网卡 %s 的第 %d 个 DNS 地址无效，请输入合法单播 IPv4 或 IPv6 地址", adapterID, index+1)
			}
		}
	}
	return nil
}

// normalizeAdapterDNS keeps one entry per adapter, normalizes every domain and
// server value (trim, lowercase, no trailing dot, canonical IP form), orders
// entries by adapter id for a stable persisted form, and drops entries whose
// lists no longer pair up.
func normalizeAdapterDNS(value []AdapterDNSConfig) []AdapterDNSConfig {
	result := make([]AdapterDNSConfig, 0, len(value))
	seen := map[string]bool{}
	for _, entry := range value {
		entry.AdapterID = strings.TrimSpace(entry.AdapterID)
		entry.Domains = normalizeAdapterDNSDomains(entry.Domains)
		entry.Servers = normalizeAdapterDNSServers(entry.Servers)
		if entry.AdapterID == "" || len(entry.Domains) == 0 || len(entry.Servers) == 0 || seen[entry.AdapterID] {
			continue
		}
		seen[entry.AdapterID] = true
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].AdapterID < result[j].AdapterID })
	if len(result) == 0 {
		return nil
	}
	return result
}

func normalizeAdapterDNSDomains(value []string) []string {
	result := make([]string, 0, len(value))
	for _, domain := range value {
		domain = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(domain), ".")))
		if domain != "" {
			result = append(result, domain)
		}
	}
	return UniqueNonEmpty(result)
}

func normalizeAdapterDNSServers(value []string) []string {
	result := make([]string, 0, len(value))
	for _, server := range value {
		if ip := net.ParseIP(strings.TrimSpace(server)); ip != nil {
			result = append(result, ip.String())
		}
	}
	return UniqueNonEmpty(result)
}

func cloneAdapterDNS(value []AdapterDNSConfig) []AdapterDNSConfig {
	if value == nil {
		return nil
	}
	result := make([]AdapterDNSConfig, 0, len(value))
	for _, entry := range value {
		entry.Domains = append([]string(nil), entry.Domains...)
		entry.Servers = append([]string(nil), entry.Servers...)
		result = append(result, entry)
	}
	return result
}
