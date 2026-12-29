package services

import (
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/networkplan"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/usersecret"
)

type upstreamPlan struct {
	outbounds []any
	processes proxyProcessPins
	udp       map[string]string // rule outbound -> SOCKS5 outbound supporting UDP
}

type proxyProcessPin struct{ name, via string }
type proxyProcessPins map[string]proxyProcessPin

func (pins proxyProcessPins) validate(rules []routing.Rule) error {
	if len(pins) == 0 {
		return nil
	}
	for _, r := range rules {
		if r.Disabled || r.MatchType != routing.MatchProcess {
			continue
		}
		pin, ok := pins[strings.ToLower(r.Value)]
		if ok && !(r.Outbound == pin.via || (r.Outbound == "direct" && pin.via == "system-direct")) {
			return fmt.Errorf("进程 %s 是本机代理内核，请移除回环规则或统一其网卡出口", r.Value)
		}
	}
	return nil
}

func (pins proxyProcessPins) routeRules() []any {
	var rules []any
	for _, name := range slices.Sorted(maps.Keys(pins)) {
		pin := pins[name]
		rules = append(rules, map[string]any{"process_name": []string{pin.name}, "outbound": pin.via})
	}
	return rules
}

// A SOCKS5 server may require UDP datagrams to come from the same IP as
// the association's TCP control socket. A pool would schedule the two
// independently. Pin only UDP associations to one member, preferring the
// most specific Windows route to the server within the selected group.
func (p networkPlan) proxyUDPDetours(servers []routing.ProxyServer, read func() ([]networkRoute, error)) map[string]string {
	lan := map[string]netip.Addr{}
	for _, server := range servers {
		if server.ForwardUDP() {
			ip, err := netip.ParseAddr(server.Address)
			if err == nil && !ip.IsLoopback() {
				lan[server.ID] = ip
			}
		}
	}
	if len(lan) == 0 {
		return nil
	}
	groups := map[string][]string{}
	for _, ch := range p.Channels {
		if len(ch.Adapters) > 1 {
			groups[ch.Name] = ch.Adapters
		}
	}
	load := sync.OnceValues(read)
	result := map[string]string{}
	for _, rule := range p.rules {
		dst, ok := lan[routing.ProxyID(rule.Outbound)]
		if !ok || rule.Disabled || result[rule.Outbound] != "" {
			continue
		}
		if members := groups[routing.BaseOutbound(rule.Outbound)]; len(members) > 0 {
			// A partial table may still contain the route for this family.
			routes, _ := load()
			result[rule.Outbound] = proxyUDPChannel(dst, members, p.bindings, routes)
		}
	}
	return result
}

func proxyUDPChannel(dst netip.Addr, members []string, bindings []AdapterView, routes []networkRoute) string {
	nics := map[int]string{}
	var chosen string
	for _, a := range bindings {
		nic := "nic_" + a.ID
		if nic == networkplan.Wired || nic == networkplan.Wireless || !slices.Contains(members, a.Name) {
			continue
		}
		idx, source := a.IfIndex, a.Address
		if dst.Is6() {
			idx, source = a.IPv6IfIndex, a.SourceIPv6
		}
		if source == "" {
			continue
		}
		if chosen == "" {
			chosen = nic // Stable member if Windows has no matching route.
		}
		nics[idx] = nic
	}
	var best networkRoute
	for _, r := range routes {
		nic := nics[int(r.InterfaceIndex)]
		if nic == "" || !r.Connected || !r.Prefix.Contains(dst) || r.ownTUN() {
			continue
		}
		if r.Prefix.Bits() > best.Prefix.Bits() ||
			r.Prefix.Bits() == best.Prefix.Bits() && r.Metric < best.Metric {
			best, chosen = r, nic
		}
	}
	return chosen
}

// An ordinary LAN proxy is reached through the selected Core channel.
// A loopback connection never goes through a physical NIC. Instead pin
// the local proxy's own outbound sockets by process before user rules.
func (o tunConfigOptions) upstreamOutbounds(rules []routing.Rule, channels map[string]string, listener func(netip.AddrPort) string) (upstreamPlan, error) {
	servers := o.Proxies
	if err := routing.ValidateProxies(rules, servers); err != nil {
		return upstreamPlan{}, err
	}
	if !routing.HasProxy(rules) {
		return upstreamPlan{}, nil
	}
	byID := map[string]routing.ProxyServer{}
	for _, p := range servers {
		byID[p.ID] = p
	}
	used := map[string]bool{}
	plan := upstreamPlan{udp: make(map[string]string), processes: make(proxyProcessPins)}
	for _, r := range rules {
		id := routing.ProxyID(r.Outbound)
		if r.Disabled || id == "" || used[r.Outbound] {
			continue
		}
		used[r.Outbound] = true
		p := byID[id]
		addr, _ := routing.ProxyAddress(p.Address, p.Port)
		via := routing.BaseOutbound(r.Outbound)
		if via == "direct" {
			via = "system-direct"
		} else if _, err := loopbackPort(channels, via); err != nil {
			return upstreamPlan{}, fmt.Errorf("代理 %s 的网卡出口不可用：%w", p.Name, err)
		}
		obj := map[string]any{"tag": r.Outbound, "type": "http", "server": p.Address, "server_port": p.Port}
		if p.Protocol == "socks5" {
			obj["type"] = "socks"
			obj["version"] = "5"
			// With no network filter sing-box negotiates UDP ASSOCIATE
			// over the same dialer as CONNECT, including the LAN detour.
			if !p.ForwardUDP() {
				obj["network"] = "tcp"
			}
		}
		if addr.Addr().IsLoopback() {
			for _, channel := range channels {
				if ep, err := netip.ParseAddrPort(channel); err == nil && ep == addr {
					return upstreamPlan{}, fmt.Errorf("代理 %s 不能指向 HypoMux 自身端口", p.Name)
				}
			}
			name := listener(addr)
			if name != "" && p.Process != "" && !strings.EqualFold(name, p.Process) {
				return upstreamPlan{}, fmt.Errorf("代理 %s 的监听进程为 %s，与配置的 %s 不符", p.Name, name, p.Process)
			}
			if name == "" {
				name = p.Process
			}
			key := strings.ToLower(name)
			switch key {
			case "":
				return upstreamPlan{}, fmt.Errorf("无法识别代理 %s 的监听进程，请先启动本机代理或在代理设置中填写进程名", p.Name)
			case "hypomux.exe", "hypomux-engine.exe", "hypomux-ui.exe":
				return upstreamPlan{}, fmt.Errorf("代理 %s 不能使用 HypoMux 自身进程", p.Name)
			case "sing-box.exe":
				if via != "system-direct" {
					return upstreamPlan{}, fmt.Errorf("sing-box.exe 与内置核心同名，请选择系统默认网卡")
				}
			}
			if previous, ok := plan.processes[key]; ok && previous.via != via {
				return upstreamPlan{}, fmt.Errorf("本机代理进程 %s 不能同时使用不同出口，请统一相关规则", name)
			}
			plan.processes[key] = proxyProcessPin{name, via}
		} else {
			obj["detour"] = via
		}
		if p.Username != "" {
			password, err := usersecret.Open(p)
			if err != nil {
				return upstreamPlan{}, err
			}
			obj["username"], obj["password"] = p.Username, password
		}
		if p.ForwardUDP() {
			tag := r.Outbound
			if nic := o.ProxyUDPDetours[tag]; nic != "" {
				if _, err := loopbackPort(channels, nic); err != nil {
					return upstreamPlan{}, fmt.Errorf("代理 %s 的 UDP 网卡出口不可用：%w", p.Name, err)
				}
				// Split UDP out so regular TCP retains full pool scheduling.
				tag = "udp-" + tag
				udp := maps.Clone(obj)
				udp["tag"], udp["detour"], udp["network"] = tag, nic, "udp"
				plan.outbounds = append(plan.outbounds, udp)
				obj["network"] = "tcp"
			}
			plan.udp[r.Outbound] = tag
		}
		plan.outbounds = append(plan.outbounds, obj)
	}
	if err := plan.processes.validate(rules); err != nil {
		return upstreamPlan{}, err
	}
	return plan, nil
}
