package agent

import (
	"context"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/app"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/config"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/processes"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/routing"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

// Only the trusted desktop can use the full editing and diagnostic surface.
// The UI reads/writes files itself. No arbitrary filesystem paths cross the
// boundary for imports, logs, exports or downloaded installers.
func (a *Agent) registerDesktop(dependencies desktopServices) {
	on := a.router.register
	withRuleReferences := func(save call) call {
		return func(ctx context.Context, peer control.Peer, req control.Request) (any, error) {
			a.gatewayRulesMu.Lock()
			defer a.gatewayRulesMu.Unlock()
			return save(ctx, peer, req)
		}
	}
	settings, engine, adapters := a.Settings, a.Engine, a.Adapters
	d := dependencies.diagnostics
	routes, sets := dependencies.routing, dependencies.ruleSets
	mtu, blocked := dependencies.mtu, dependencies.blocked
	tun := engine.PreflightService()
	withScheduling := func(save call) call {
		return func(ctx context.Context, peer control.Peer, req control.Request) (any, error) {
			result, err := save(ctx, peer, req)
			if err == nil {
				a.publishScheduling()
			}
			return result, err
		}
	}
	on("adapters.list", zero(adapters.List))
	on("adapters.refresh", zero(adapters.Refresh))
	on("adapters.allow", two(engine.SetEgressAllowed))
	on("adapters.save", withScheduling(three(adapters.SaveSelection)))
	on("adapters.schedule", withScheduling(three(engine.SaveScheduling)))
	on("adapters.select", one(engine.SaveDiagnosticSelection))
	on("hotspot.adapters", zero(engine.HotspotAdapters))
	on("hotspot.preferences.save", one(func(c services.HotspotConfig) (any, error) { return nil, engine.SaveHotspotPreferences(c) }))
	on("hotspot.preferences", zero(engine.HotspotPreferences))
	on("hotspot.session", one(engine.HotspotSessionConfig))
	on("hotspot.status", get(engine.HotspotStatus))
	on("hotspot.start", one(engine.StartHotspot))
	on("hotspot.stop", zero(engine.StopHotspot))
	on("steam.status", zero(func() (services.SteamCDNStatus, error) { return engine.SteamCDNStatus(false) }))
	on("steam.reset", zero(func() (services.SteamCDNStatus, error) { return engine.SteamCDNStatus(true) }))
	on("steam.enable", one(func(enabled bool) (config.Settings, error) {
		current, err := engine.SetSteamCDNEnabled(enabled)
		return current.Settings, err
	}))
	on("connections.list", zero(engine.Connections))
	on("maintenance.wfp", zero(engine.RepairWFP))
	on("routing.get", zero(routes.Snapshot))
	on("routing.validate", two(func(rule routing.Rule, rules []routing.Rule) (routing.Validation, error) {
		return routes.Validate(rule, rules), nil
	}))
	on("routing.preview", four(routes.PreviewBatch))
	on("routing.proxy.check", two(app.CheckProxyPort))
	on("routing.proxy.probe", func(ctx context.Context, _ control.Peer, req control.Request) (any, error) {
		var edit app.ProxyEdit
		if err := params(req, &edit); err != nil {
			return nil, err
		}
		p, err := routes.ProxyForProbe(edit)
		if err != nil {
			return nil, err
		}
		return services.ProbeProxy(ctx, p)
	})
	on("routing.proxy.save", withRuleReferences(two(routes.SaveProxy)))
	on("routing.save", withRuleReferences(three(routes.SaveOrderedChecked)))
	on("routing.processes", zero(processes.List))
	on("routing.choices", zero(processes.Choices))
	on("routing.import", one(routes.ImportContent))
	on("routing.export", two(routes.ExportContent))
	on("mtu.current", one(mtu.Current))
	on("mtu.detect", two(mtu.Detect))
	on("mtu.cancel", get(func() any { mtu.Cancel(); return nil }))
	on("mtu.apply", one(mtu.Apply))
	on("mtu.restore", one(mtu.Restore))
	on("transfer.start", one(d.StartLocalTransfer))
	on("transfer.status", get(d.LocalTransferStatus))
	on("local.usage", zero(engine.LocalUsage))
	on("transfer.action", one(d.LocalTransferAction))
	on("diagnostics.latest", get(d.Latest))
	on("diagnostics.run", one(d.Run))
	on("diagnostics.cancel", get(d.Cancel))
	on("diagnostics.logs", get(d.Logs))
	on("diagnostics.export", zero(d.ExportLogs))
	on("diagnostics.directory", zero(d.LogDirectory))
	on("nat.latest", get(d.NATLatest))
	on("nat.run", two(d.RunNAT))
	on("nat.cancel", get(d.CancelNAT))
	on("nat.servers", get(d.NATServers))
	on("nat.select", one(d.SelectNATServer))
	on("nat.add", two(d.AddNATServer))
	on("nat.remove", one(d.RemoveNATServer))
	on("nat.reset", zero(d.ResetNATServers))
	on("nat.firewall", get(d.NATFirewallState))
	on("nat.allow", zero(d.AllowNATFirewallTraffic))
	on("tun.latest", get(tun.Latest))
	on("tun.preflight", func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
		var ids []string
		if err := params(r, &ids); err != nil {
			return nil, err
		}
		return tun.PreflightContext(ctx, ids)
	})
	on("config.get", get(settings.Current))
	on("config.patch", two(a.patchSettings))
	loginPreference := func(save func(bool) (config.Settings, error)) call {
		return one(func(enabled bool) (config.Settings, error) {
			current, err := save(enabled)
			if err == nil && !enabled && a.host.CancelBoot != nil {
				// A scan already in flight must not start a session after this
				// change, even if the preference is enabled again immediately.
				a.host.CancelBoot()
			}
			return current, err
		})
	}
	on("config.autostart", loginPreference(settings.SetAutostart))
	on("config.autoconnect", loginPreference(settings.SetAutoStartEngine))
	on("config.path", get(settings.ConfigPath))
	on("config.migration", get(settings.MigrationStatus))
	replaceProfile := func(rollback bool) call {
		return zero(func() (config.Settings, error) {
			cfg, err := engine.ReplaceLegacyProfile(rollback)
			if err == nil {
				a.updater.ChannelChanged()
				a.revokeApproval()
				a.publishScheduling()
			}
			return cfg.Settings, err
		})
	}
	on("config.import", withRuleReferences(replaceProfile(false)))
	on("config.rollback", withRuleReferences(replaceProfile(true)))
	on("domains.list", zero(blocked.List))
	on("domains.remove", two(func(adapter, domain string) (any, error) { return nil, blocked.Remove(adapter, domain) }))
	on("domains.clear", zero(func() (any, error) { return nil, blocked.Clear() }))
	on("rulesets.entries", four(sets.Entries))
	on("rulesets.lookup", two(sets.Lookup))
	on("rulesets.snapshot", get(sets.Snapshot))
	on("rulesets.save", withRuleReferences(two(sets.SaveChecked)))
	on("rulesets.refresh", func(ctx context.Context, _ control.Peer, r control.Request) (any, error) {
		var id, revision string
		if err := params(r, &id, &revision); err != nil {
			return nil, err
		}
		return sets.Refresh(ctx, id, revision)
	})
	a.registerMultipath()
	a.registerGateway()
	a.registerUpdates()
}

type desktopServices struct {
	diagnostics *services.DiagnosticsService
	routing     *app.Routing
	ruleSets    *app.RuleSets
	mtu         *services.MTUService
	blocked     *services.BlockedDomainService
}
