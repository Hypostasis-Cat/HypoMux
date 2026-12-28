package agent

import (
	"fmt"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/observe"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

func (a *Agent) registerNetworkTools() {
	on := a.router.register
	on("network.settings", get(a.networkSettings), control.CLI)
	on("network.configure", a.configureNetwork, control.CLI)
	on("gateway.status", get(func() control.GatewaySummary { return a.gatewaySummary(a.State().Snapshot, time.Now()) }), control.CLI)
	on("steam.summary", zero(func() (control.SteamSummary, error) {
		s, err := a.Engine.SteamCDNStatus(false)
		if err != nil {
			return control.SteamSummary{}, err
		}
		return steamSummary(a.Settings.Observation().SteamCDNEnabled, s), nil
	}), control.CLI)
	on("rules.summary", get(a.rulesSummary), control.CLI)
}

// Use per-Agent aliases even for the server and interface slot. A gateway
// slot may be outside the current aggregation pool and has its own identity.
func (a *Agent) gatewaySummary(s observe.EngineSnapshot, now time.Time) control.GatewaySummary {
	out := control.GatewaySummary{State: "inactive", Unit: "bit/s", Paths: []control.GatewayLink{}}
	if s.Stale {
		out.State = "stale"
		return out
	}
	if !activeSample(s) || s.Mode != "tun" {
		return out
	}
	out.State = "no_samples"
	for _, p := range s.GatewayPaths {
		if p.IfIndex < 1 || p.ExitID == "" || p.SampledAt.IsZero() {
			continue
		}
		server := p.ServerID
		if server == "" {
			server = p.ExitID
		}
		row := control.GatewayLink{
			ID:   a.alias("path", fmt.Sprintf("%s/%s/%d", p.ExitID, server, p.IfIndex)),
			Exit: a.alias("exit", p.ExitID), Server: a.alias("server", server), SampledAt: p.SampledAt,
			Alternate: p.ServerID != "" && "remote_"+p.ServerID != p.ExitID,
			State:     "stale",
		}
		if age := now.Sub(p.SampledAt); age >= 0 && age <= 4*time.Second {
			switch p.State {
			case "active", "idle", "connecting", "degraded", "offline":
				row.State = p.State
				if p.State != "offline" {
					row.Down, row.Up, row.RTT, row.TCP, row.UDP = p.DownBPS, p.UpBPS, p.RTTMS, p.TCP, p.UDP
				}
			}
		}
		if row.Alternate && (row.TCP > 0 || row.UDP > 0 || row.Up > 0 || row.Down > 0) {
			out.AlternateInUse = true
		}
		if row.State != "stale" {
			out.State = "observed"
		}
		out.Paths = append(out.Paths, row)
	}
	if len(out.Paths) > 0 && out.State == "no_samples" {
		out.State = "stale"
	}
	return out
}

func steamSummary(configured bool, s services.SteamCDNStatus) control.SteamSummary {
	state := s.RuntimeState
	switch state {
	case "offline", "unsupported", "stopped", "disabled", "running":
	default:
		state = "unknown"
	}
	return control.SteamSummary{Configured: configured, Available: s.Available, Enabled: s.Enabled, State: state,
		SampledAt: s.SampledAt, Recognized: s.Recognized, Replacements: s.EffectiveReplacements,
		Fallbacks: s.Fallbacks, SwitchedBytes: s.SwitchedBytes, OriginalBytes: s.OriginalBytes, Failures: s.TransferFailures}
}

func (a *Agent) rulesSummary() control.RulesSummary {
	r := a.Settings.Routing()
	out := control.RulesSummary{Total: len(r.Rules), Subscriptions: len(r.Sets), State: "saved"}
	for _, row := range r.Rules {
		if row.Disabled {
			continue
		}
		out.Enabled++
		switch row.MatchType {
		case routing.MatchDomain:
			out.Domain++
		case routing.MatchIP:
			out.IP++
		case routing.MatchProcess:
			out.Process++
		}
	}
	for _, sub := range r.Sets {
		if !sub.Disabled {
			out.EnabledSubscriptions++
		}
		if sub.PendingDownload {
			out.PendingDownloads++
		}
	}
	s := a.State().Snapshot
	if s.Stale || s.CleanupPending {
		out.State = "unknown"
	} else if activeSample(s) && s.Mode == "tun" {
		// Manifest compatibility does not prove the watcher loaded the files.
		out.State = "compatible"
		if required, reason := a.Engine.RulePublisher().RestartRequirement(r.Rules, r.Sets, r.Proxies...); required {
			out.State = "restart_required"
			switch reason {
			case "proxy_changed", "remote_exit", "external_ruleset_changed", "priority_changed", "outbound_changed", "enable_fakeip", "manifest_unavailable":
				out.RestartReason = reason
			default:
				out.RestartReason = "other"
			}
		}
	}
	return out
}
