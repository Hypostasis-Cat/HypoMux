package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/rulepublish"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/protocol/socks"
)

// The TUN keeps fixed, authenticated loopback outbounds throughout a
// session. New connections take one atomic snapshot. Existing sockets
// retain the upstream they negotiated, even while another edit is saved.
type liveProxies struct {
	ctx       context.Context
	password  string
	listener  net.Listener
	slots     []string
	network   networkPlan
	endpoints map[string]string
	system    AdapterView
	current   atomic.Pointer[proxyTable]
	legs      sync.Map // proxySocket -> live slot, for hiding Core transport legs
}

type proxyTable struct {
	bindings map[string]string
	routes   map[string]proxyRouteInfo
	clients  map[string]upstreamClient
	pins     proxyProcessPins
}

func sessionToken() string {
	var raw [16]byte
	rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

// Set up before the TUN is activated. The lease and all forwarding
// goroutines are owned by the same start attempt as remote exits.
func startLiveProxies(routes *tunRoutes, network networkPlan, servers []routing.ProxyServer, endpoints map[string]string, system AdapterView) (*liveProxies, error) {
	cfg := routeListenConfig()
	ctx, cancel := context.WithCancel(context.Background())
	ln, err := cfg.Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		cancel()
		return nil, err
	}
	h := &liveProxies{ctx: ctx, password: sessionToken(), listener: ln, network: network, endpoints: maps.Clone(endpoints), system: system}
	keys := map[string]bool{}
	for _, r := range routing.ProxyBindings(network.rules, network.defaultProxy) {
		if !r.Disabled && routing.ProxyID(r.Outbound) != "" {
			keys[r.Outbound] = true
		}
	}
	// Spare tags allow adding routes without spawning more listeners.
	for i := range len(keys) + 8 {
		h.slots = append(h.slots, fmt.Sprintf("proxy_%024x_direct", i+1))
	}
	_, apply, err := h.prepare(network.rules, servers)
	if err != nil || apply == nil {
		cancel()
		ln.Close()
		if err == nil {
			err = errors.New("代理初始出口不可用")
		}
		return nil, err
	}
	apply()
	routes.proxies = h
	previous := routes.cancel
	routes.cancel = func() { cancel(); previous() }
	routes.workers.Go(func() {
		defer ln.Close()
		stop := context.AfterFunc(ctx, func() { ln.Close() })
		defer stop()
		limit := make(chan struct{}, 1024)
		for {
			c, err := ln.Accept()
			if err != nil {
				if ctx.Err() == nil {
					routes.once.Do(func() { close(routes.failed) })
					cancel()
				}
				return
			}
			select {
			case limit <- struct{}{}:
				routes.workers.Go(func() { defer func() { <-limit }(); h.forward(c) })
			default:
				c.Close()
			}
		}
	})
	return h, nil
}

func (h *liveProxies) declared() (upstreamPlan, *rulepublish.ProxySession) {
	current := h.current.Load()
	plan := upstreamPlan{processes: current.pins, udp: map[string]string{}}
	for _, slot := range h.slots {
		o := socksOutbound(slot, h.listener.Addr().(*net.TCPAddr).Port)
		o["username"], o["password"] = slot, h.password
		plan.outbounds = append(plan.outbounds, o)
		plan.udp[slot] = slot
	}
	return plan, &rulepublish.ProxySession{
		Context: h.ctx, ID: sessionToken(), Initial: current.bindings, DefaultProxy: h.network.defaultProxy,
		Prepare: h.prepare, CheckProcesses: current.pins.validate,
	}
}

func (h *liveProxies) prepare(rules []routing.Rule, servers []routing.ProxyServer) (map[string]string, func(), error) {
	if h.ctx.Err() != nil {
		return nil, nil, nil
	}
	old := h.current.Load()
	p := h.network
	// route.final stays pinned until restart, even if its saved preference
	// changes. Deleting the previous server must not unbind its live slot.
	if id := routing.ProxyID(p.defaultProxy); old != nil && id != "" &&
		!slices.ContainsFunc(servers, func(s routing.ProxyServer) bool { return s.ID == id }) {
		return nil, nil, nil
	}
	rules = routing.ProxyBindings(rules, p.defaultProxy)
	p.rules = rules
	options := tunConfigOptions{Proxies: servers, ProxyUDPDetours: p.proxyUDPDetours(servers, readNetworkRoutes)}
	for _, r := range rules {
		if r.Disabled || routing.ProxyID(r.Outbound) == "" {
			continue
		}
		base := routing.BaseOutbound(r.Outbound)
		if old != nil && base != "direct" && h.endpoints[base] == "" {
			return nil, nil, nil
		}
	}
	plan, err := options.upstreamOutbounds(rules, h.endpoints, proxyListenerName)
	if err != nil {
		return nil, nil, err
	}
	if old != nil && !maps.Equal(old.pins, plan.processes) {
		return nil, nil, nil
	}
	next := &proxyTable{bindings: map[string]string{}, routes: map[string]proxyRouteInfo{}, clients: map[string]upstreamClient{}, pins: plan.processes}
	if old != nil {
		next.bindings = maps.Clone(old.bindings)
		// Already open sockets may outlive their rule. Slots are never reused.
		next.routes = maps.Clone(old.routes)
	}
	available := slices.Clone(h.slots)
	for _, tag := range next.bindings {
		available = slices.DeleteFunc(available, func(s string) bool { return s == tag })
	}
	byID := map[string]routing.ProxyServer{}
	for _, srv := range servers {
		byID[srv.ID] = srv
	}
	for _, raw := range plan.outbounds {
		o := raw.(map[string]any)
		target := o["tag"].(string)
		id := routing.ProxyID(target)
		if id == "" {
			continue
		} // UDP-only detours are attached below.
		slot := next.bindings[target]
		if slot == "" {
			if len(available) == 0 {
				return nil, nil, nil
			}
			slot, available = available[0], available[1:]
			next.bindings[target] = slot
		}
		srv := byID[id]
		if M.ParseSocksaddrHostPort(srv.Address, uint16(srv.Port)).String() == h.listener.Addr().String() {
			return nil, nil, errors.New("代理不能指向会话自身")
		}
		password, _ := o["password"].(string)
		via, _ := o["detour"].(string)
		tcp := h.transport(via)
		udp := tcp
		if nic := options.ProxyUDPDetours[target]; nic != "" {
			udp = h.transport(nic)
		}
		next.clients[slot] = upstreamClient{spec: srv.ProxySpec, password: password, tcp: tcp, udp: udp}
		next.routes[slot] = h.proxyRouteInfo(id, srv.Name, routing.BaseOutbound(target))
	}
	return next.bindings, func() { h.current.Store(next) }, nil
}

func (h *liveProxies) transport(name string) N.Dialer {
	switch name {
	case "":
		return N.SystemDialer
	case "system-direct":
		return &proxySystemDialer{AdapterView: h.system}
	default:
		return socks.NewClient(N.SystemDialer, M.ParseSocksaddr(h.endpoints[name]), socks.Version5, "", "")
	}
}

type proxySystemDialer struct {
	N.DefaultDialer
	AdapterView
}

func (d proxySystemDialer) DialContext(ctx context.Context, network string, dst M.Socksaddr) (net.Conn, error) {
	ip := net.ParseIP(d.Address)
	if dst.IsIPv6() {
		ip = net.ParseIP(d.SourceIPv6)
	}
	if ip == nil {
		return nil, errors.New("系统默认网卡缺少代理地址族")
	}
	dial := net.Dialer{LocalAddr: &net.TCPAddr{IP: ip}, Timeout: 10 * time.Second}
	if network == "udp" {
		dial.LocalAddr = &net.UDPAddr{IP: ip}
	}
	return dial.DialContext(ctx, network, dst.String())
}
