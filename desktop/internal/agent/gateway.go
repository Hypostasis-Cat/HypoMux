package agent

import (
	"context"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/engineclient"
)

type gatewayLink struct {
	IfIndex int    `json:"if_index"`
	Source  string `json:"source_ipv4"`
	Name    string `json:"name"`
}

type gatewayInspection struct {
	engineclient.GatewayReply
	Servers   []engineclient.GatewayServer `json:"servers"`
	Inventory []gatewayLink                `json:"inventory"`
}

func (a *Agent) gatewayLinks() ([]gatewayLink, error) {
	inventory, err := a.approvalInventory()
	if err != nil {
		return nil, err
	}
	links := make([]gatewayLink, 0, len(inventory))
	for _, v := range inventory {
		ip, err := netip.ParseAddr(v.Address)
		if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() || v.IfIndex <= 0 || !v.Operational ||
			v.IsVirtual || (!v.Selected && !v.Allowed) || (v.Kind != "ethernet" && v.Kind != "wifi") {
			continue
		}
		links = append(links, gatewayLink{IfIndex: v.IfIndex, Source: v.Address, Name: v.Name})
	}
	return links, nil
}

func (a *Agent) registerGateway() {
	a.router.register("gateway.setup", a.gatewayHandler(engineclient.RunGateway), control.Desktop)
}

// Only explicit verification and save touch the network. The inventory in
// the UI is informational: re-check consent and binding on every operation.
func (a *Agent) gatewayHandler(run func(context.Context, string, engineclient.GatewayRequest) engineclient.GatewayReply) call {
	plan := filepath.Join(filepath.Dir(a.Settings.ConfigPath()), "multipath", "plan.json")
	active := make(chan struct{}, 1)
	var recent [64]string
	next := 0
	fail := func(code string) engineclient.GatewayReply {
		return engineclient.GatewayReply{State: "error", Error: code}
	}
	return boundedWait(2, func(parent context.Context, p control.Peer, r control.Request) (any, error) {
		if p.PID == 0 {
			return nil, control.Failure("forbidden", "未识别桌面进程")
		}
		if r.AgentID != a.router.id {
			return nil, control.Failure("stale", "请先核对后台身份")
		}
		if len(r.Params) != 1 {
			return fail("invalid_request"), nil
		}
		q, code := engineclient.ParseGateway(r.Params[0])
		if code != "" {
			return fail(code), nil
		}
		ctx, cancel := context.WithTimeout(parent, 20*time.Second)
		defer cancel()
		// Re-entering this page while a request is in flight must read its
		// committed outcome, even when the original window lost the reply.
		// Allow one waiting reader, never queue a write or another probe.
		if q.Action == "inspect" {
			select {
			case active <- struct{}{}:
			case <-ctx.Done():
				return fail("timeout"), nil
			}
		} else {
			select {
			case active <- struct{}{}:
			default:
				return fail("busy"), nil
			}
		}
		defer func() { <-active }()
		if a.draining.Load() {
			return fail("busy"), nil
		}
		if q.Action != "inspect" {
			if slices.Contains(recent[:], r.ID) {
				return nil, control.Failure("stale", "请重新读取云端网关状态")
			}
			recent[next] = r.ID
			next = (next + 1) % len(recent)
		}
		if q.Action == "delete" {
			if !a.gatewayRulesMu.TryLock() {
				return fail("busy"), nil
			}
			defer a.gatewayRulesMu.Unlock()
			state := a.Settings.Routing()
			exit := "remote_" + q.ServerID
			if a.Settings.Cached().DefaultOutbound == exit {
				return fail("in_use"), nil
			}
			// A disabled rule must also retain its original paired exit.
			for _, rule := range state.Rules {
				if rule.Outbound == exit {
					return fail("in_use"), nil
				}
			}
			for _, set := range state.Sets {
				if set.Outbound == exit {
					return fail("in_use"), nil
				}
			}
		}
		if q.Action == "inspect" || q.Action == "save" || q.Action == "verify" {
			links, err := a.gatewayLinks()
			if err != nil {
				return fail("adapters"), nil
			}
			if q.Action == "inspect" {
				res := run(ctx, plan, q)
				servers := res.Servers
				if servers == nil {
					servers = []engineclient.GatewayServer{}
					// A previous Core may still return its single managed exit.
					if res.State == "ok" && res.Profile != nil && res.ExitID != "" {
						servers = append(servers, engineclient.GatewayServer{ID: strings.TrimPrefix(res.ExitID, "remote_"),
							Profile: *res.Profile, ExitID: res.ExitID, Adapters: res.Adapters})
					}
				}
				return gatewayInspection{GatewayReply: res, Servers: servers, Inventory: links}, nil
			}
			for _, adapter := range q.Adapters {
				if !slices.ContainsFunc(links, func(link gatewayLink) bool {
					return adapter.IfIndex == link.IfIndex && adapter.Source == link.Source
				}) {
					return fail("adapters"), nil
				}
			}
		}
		return run(ctx, plan, q), nil
	})
}
