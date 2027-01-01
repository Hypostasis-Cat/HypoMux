package services

import (
	"crypto/sha256"
	"encoding/binary"
	"net"
	"slices"
	"strings"
)

// The TUN reports the application's destination and the authenticated
// outbound slot. Core may see only a private proxy endpoint, or no socket
// at all for a loopback server. Only use slots from this running session.
type proxyRouteInfo struct {
	id, name, base, adapter string
}

func (h *liveProxies) proxyRouteInfo(id, name, base string) proxyRouteInfo {
	info := proxyRouteInfo{id: id, name: name, base: base}
	if base == "direct" {
		info.adapter = h.system.Name
	} else {
		for _, ch := range h.network.Channels {
			if ch.Name == base && len(ch.Adapters) == 1 {
				info.adapter = ch.Adapters[0]
				break
			}
		}
	}
	return info
}

type proxySocket struct {
	client string
	udp    bool
}

// Record our end of a Core detour once per socket. Matching only on the
// proxy's address would hide unrelated apps contacting the same server.
func (h *liveProxies) trackProxyLeg(slot string, c net.Conn) func() {
	local := c.LocalAddr()
	key := proxySocket{client: local.String(), udp: strings.HasPrefix(local.Network(), "udp")}
	h.legs.Store(key, slot)
	return func() { h.legs.Delete(key) }
}

func (h *liveProxies) splitConnections(core []connectionTelemetry, flows []clashConnection, names map[string]string) ([]connectionTelemetry, []clashConnection, []ConnectionView) {
	views := make([]ConnectionView, 0, len(core))
	if h == nil || len(flows) == 0 {
		return core, flows, views
	}
	table := h.current.Load()
	if table == nil || len(table.routes) == 0 {
		return core, flows, views
	}
	type slotKey struct {
		slot string
		udp  bool
	}
	var slots []slotKey
	active := map[string]bool{}
	flows = slices.DeleteFunc(flows, func(flow clashConnection) bool {
		for _, slot := range flow.Chains {
			info, ok := table.routes[slot]
			if !ok || flow.ID == "" || flow.Metadata.DestinationPort == "" {
				continue
			}
			// A deleted entry can still have open sockets on its old slot.
			if name := names[info.id]; name != "" {
				info.name = name
			}
			views = append(views, proxyConnectionView(flow, info))
			slots = append(slots, slotKey{slot, strings.EqualFold(flow.Metadata.Network, "udp")})
			active[slot] = true
			return true
		}
		return false
	})
	if len(views) == 0 {
		return core, flows, views
	}
	// A shared pool can use several NICs simultaneously. Report an actual
	// adapter only when the observed transports agree, never guess by time.
	adapters := map[slotKey]string{}
	core = slices.DeleteFunc(core, func(item connectionTelemetry) bool {
		udp := strings.Contains(strings.ToLower(item.Protocol), "udp")
		v, ok := h.legs.Load(proxySocket{item.Client, udp})
		if !ok || item.Channel == "" || !active[v.(string)] {
			return false
		}
		key := slotKey{v.(string), udp}
		if prev, seen := adapters[key]; seen && prev != item.Adapter {
			adapters[key] = ""
		} else {
			adapters[key] = item.Adapter
		}
		return true
	})
	for i, key := range slots {
		if adapter := adapters[key]; adapter != "" {
			views[i].Adapter = adapter
			views[i].Outbound, views[i].OutboundDetail = connectionOutbound(table.routes[key.slot].base, adapter)
		}
	}
	return core, flows, views
}

func proxyConnectionView(flow clashConnection, info proxyRouteInfo) ConnectionView {
	m := flow.Metadata
	// Reserve the upper half of the JavaScript safe integer range. A Clash
	// UUID stays stable across polls and independent of Core's sequential IDs.
	hash := sha256.Sum256([]byte(flow.ID))
	id := uint64(1<<52) | (binary.BigEndian.Uint64(hash[:8]) >> 12)
	domain := clashDomain(normalizeConnectionHost(m.Host))
	ip := net.ParseIP(strings.Trim(m.DestinationIP, "[]"))
	if ip == nil {
		ip = net.ParseIP(strings.Trim(m.Host, "[]"))
	}
	var remote, client string
	if ip != nil {
		remote = ip.String()
	}
	if m.SourceIP != "" && m.SourcePort != "" {
		client = net.JoinHostPort(m.SourceIP, string(m.SourcePort))
	}
	host := domain
	if host == "" {
		host = remote
	}
	var target string
	if host != "" {
		target = net.JoinHostPort(host, string(m.DestinationPort))
	}
	outbound, detail := connectionOutbound(info.base, info.adapter)
	return ConnectionView{
		ID: id, Process: clashProcessName(m), Protocol: m.Network, Client: client,
		Target: target, Domain: domain,
		RemoteIP: remote, RemotePort: string(m.DestinationPort), Adapter: info.adapter,
		Outbound: outbound, OutboundDetail: detail, ProxyName: info.name,
		StartedAt: flow.Start, BytesUp: flow.Upload, BytesDown: flow.Download,
	}
}
