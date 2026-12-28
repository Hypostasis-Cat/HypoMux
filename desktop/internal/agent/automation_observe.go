package agent

import (
	"context"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/releaseversion"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func activeSample(s observe.EngineSnapshot) bool {
	return (s.Phase == "running" || s.Phase == "degraded") && !s.Stale && !s.CleanupPending
}

func cliStatus(s observe.EngineSnapshot) status {
	result := publicStatus(s)
	active := activeSample(s)
	if active {
		result.SessionID = s.SessionID
	}
	valid := active && s.RateValid
	result.SampleValid = &valid
	if s.Mode == "tun" {
		result.Connectivity = "unknown"
		if active {
			switch s.TUNConnectivity {
			case "verified", "unverified", "skipped":
				result.Connectivity = s.TUNConnectivity
			}
			result.IPv4OnlyFallback = s.IPv4OnlyFallback
		}
	}
	if active && s.Mode == "proxy" && s.ActiveProxy != nil {
		takeover := s.ActiveProxy.SystemProxyTakeover
		result.SystemProxyTakeover = &takeover
	}
	return result
}

func cliView(view observe.View) status {
	s := cliStatus(view.Snapshot)
	s.Sequence = view.Sequence
	return s
}

func proxyStatus(s observe.EngineSnapshot) control.ProxyStatus {
	result := control.ProxyStatus{Phase: s.Phase, Mode: s.Mode, Stale: s.Stale}
	// The saved preferences may already refer to the next session.
	if p := s.ActiveProxy; activeSample(s) && s.Mode == "proxy" && p != nil {
		result.Active = true
		result.HTTPPort, result.SOCKSPort = p.HTTPPort, p.SOCKSPort
		result.SystemProxyTakeover = p.SystemProxyTakeover
	}
	return result
}

func agentVersion(s observe.EngineSnapshot) control.AgentVersion {
	v := control.AgentVersion{Agent: releaseversion.CurrentVersion, CoreConnected: s.CoreConnected && !s.Stale}
	if v.CoreConnected {
		v.Core = s.CoreVersion
	}
	return v
}

// Only a point-in-time inventory can establish whether a device is online.
// Streaming readers use the immutable sample and never initiate an OS scan.
func (a *Agent) linksFor(s observe.EngineSnapshot, inventory []services.AdapterView, scanned, cli bool) []link {
	runtime := make(map[string]observe.AdapterRuntime, len(s.Adapters))
	for _, r := range s.Adapters {
		runtime[r.ID] = r
		if !scanned {
			inventory = append(inventory, services.AdapterView{ID: r.ID, Kind: r.Kind})
		}
	}
	if cli {
		inventory = a.Settings.ObservedLinks(inventory)
	}
	result := make([]link, 0, len(inventory))
	for _, row := range inventory {
		kind := row.Kind
		if kind != "wifi" && kind != "ethernet" {
			kind = "unknown"
		}
		l := link{ID: a.linkID(row.ID), Kind: kind, Allowed: row.Allowed, Selected: row.Selected, Weight: row.Weight}
		r, found := runtime[row.ID]
		if cli {
			if scanned {
				online := row.Usable()
				l.Online = &online
				v4 := row.Operational && row.Address != ""
				l.IPv4Available = &v4
			}
			present := found && activeSample(s) && (!scanned || row.Usable())
			valid, member := present && r.RateValid, present && r.PoolMember
			l.SampleValid, l.Participating = &valid, &member
			l.Health = "unknown"
			if present {
				l.SampledAt = s.SampledAt
				l.Connections = r.Connections
				if !scanned && r.Weight > 0 {
					l.Weight = r.Weight
				}
				switch r.HealthState {
				case "healthy", "cooldown", "probing":
					l.Health = r.HealthState
				}
			}
			if valid {
				l.Download, l.Upload = r.DownloadBPS, r.UploadBPS
			}
		} else if found {
			l.Download, l.Upload, l.Connections = r.DownloadBPS, r.UploadBPS, r.Connections
		}
		result = append(result, l)
	}
	return result
}

func (a *Agent) traffic(view observe.View) control.TrafficSnapshot {
	return control.TrafficSnapshot{AutomationStatus: cliView(view), Adapters: a.linksFor(view.Snapshot, nil, false, true)}
}

func (a *Agent) registerObservations() {
	on := a.router.register
	on("version", get(func() control.AgentVersion { return agentVersion(a.State().Snapshot) }), control.CLI)
	on("proxy.show", get(func() control.ProxyStatus { return proxyStatus(a.State().Snapshot) }), control.CLI)
	on("status", func(_ context.Context, p control.Peer, r control.Request) (any, error) {
		if err := params(r); err != nil {
			return nil, err
		}
		view := a.State()
		if p.Role == control.CLI {
			return cliView(view), nil
		}
		return publicView(view), nil
	}, control.CLI, control.MCP)
	on("links", func(_ context.Context, p control.Peer, r control.Request) (any, error) {
		if err := params(r); err != nil {
			return nil, err
		}
		inventory, err := a.Adapters.List()
		if err != nil {
			return nil, err
		}
		return a.linksFor(a.State().Snapshot, inventory, true, p.Role == control.CLI), nil
	}, control.CLI, control.MCP)
	on("traffic", get(func() control.TrafficSnapshot { return a.traffic(a.State()) }), control.CLI)
	// Both kinds of subscription share the original 16 observer slots.
	wait := boundedWait(16, func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
		if r.AgentID != a.router.id {
			return nil, control.Failure("stale", "后台已更换，请重新查询")
		}
		var since uint64
		if err := params(r, &since); err != nil {
			return nil, err
		}
		poll, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		view := a.project(a.state.Wait(poll, since))
		if r.Method == "traffic.wait" {
			return a.traffic(view), nil
		}
		return cliView(view), nil
	})
	on("status.wait", wait, control.CLI)
	on("traffic.wait", wait, control.CLI)
}
