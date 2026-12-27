package services

import "github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"

// Device discovery and link-local traffic belong to their original links,
// not to the aggregation SOCKS path. Keep the exclusion at the TUN boundary:
// a direct outbound after interception cannot preserve interface scope.
// Do not bypass RFC1918/ULA wholesale: that would swallow user routing rules
// and VPN subnets. These fixed exclusions also work for devices started later.
func (o tunConfigOptions) routeExclusions(dns dnsResolveResult) []string {
	exclusions := []string{
		"169.254.0.0/16",
		"224.0.0.0/4",
		"255.255.255.255/32",
	}
	if o.IPv6Available || o.GuardRemoteIPv6 {
		exclusions = append(exclusions, "fe80::/10", "ff00::/8")
	}
	var bootstrap []string
	if normalizeTunDNSPolicy(o.DNSPolicy) != "system" {
		bootstrap = dnsBootstrapRouteExclusions(dns)
	}
	for _, result := range o.DNSUpstreams {
		bootstrap = append(bootstrap, dnsBootstrapRouteExclusions(result)...)
	}
	return config.UniqueNonEmpty(append(exclusions, o.remoteDNSExclusions(bootstrap)...))
}
