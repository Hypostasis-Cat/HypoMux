package agent

import (
	"context"
	"sync"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/services"
)

// Only the trusted desktop can use the full editing and diagnostic surface.
// The UI reads/writes files itself. No arbitrary filesystem paths cross the
// boundary for imports, logs, exports or downloaded installers.
func (a *Agent) registerDesktop(dependencies desktopServices) {
	on := a.router.register
	settings, engine, adapters := a.Settings, a.Engine, a.Adapters
	d := dependencies.diagnostics
	routing, sets := dependencies.routing, dependencies.ruleSets
	mtu, blocked := dependencies.mtu, dependencies.blocked
	tun := engine.PreflightService()
	on("adapters.list", zero(adapters.List))
	on("adapters.refresh", zero(adapters.Refresh))
	on("adapters.allow", two(engine.SetEgressAllowed))
	on("adapters.save", three(adapters.SaveSelection))
	on("adapters.schedule", three(engine.SaveScheduling))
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
	on("steam.enable", one(engine.SetSteamCDNEnabled))
	on("connections.list", zero(engine.Connections))
	on("maintenance.wfp", zero(engine.RepairWFP))
	on("routing.get", zero(routing.Snapshot))
	on("routing.validate", two(func(rule services.RoutingRule, rules []services.RoutingRule) (services.RoutingValidation, error) {
		return routing.Validate(rule, rules), nil
	}))
	on("routing.preview", four(routing.PreviewBatch))
	on("routing.save", three(routing.SaveOrderedChecked))
	on("routing.processes", zero(routing.ListProcesses))
	on("routing.choices", zero(routing.ListProcessChoices))
	on("routing.import", one(routing.ImportContent))
	on("routing.export", two(routing.ExportContent))
	on("mtu.current", one(mtu.Current))
	on("mtu.detect", two(mtu.Detect))
	on("mtu.cancel", get(func() any { mtu.Cancel(); return nil }))
	on("mtu.apply", one(mtu.Apply))
	on("mtu.restore", one(mtu.Restore))
	on("diagnostics.latest", get(d.Latest))
	on("diagnostics.run", one(d.Run))
	on("diagnostics.cancel", get(d.Cancel))
	on("diagnostics.logs", get(d.Logs))
	on("diagnostics.export", zero(d.ExportLogs))
	on("diagnostics.directory", zero(d.LogDirectory))
	on("nat.latest", get(d.NATLatest))
	on("nat.run", two(func(adapter, server string) (services.NATDetectionResult, error) {
		return engine.RunStoppedNAT(func() (services.NATDetectionResult, error) { return d.RunNAT(adapter, server) })
	}))
	on("nat.cancel", get(d.CancelNAT))
	on("nat.servers", get(d.NATServers))
	on("nat.select", one(d.SelectNATServer))
	on("nat.add", two(d.AddNATServer))
	on("nat.remove", one(d.RemoveNATServer))
	on("nat.reset", zero(d.ResetNATServers))
	on("nat.firewall", get(d.NATFirewallState))
	on("nat.allow", zero(d.AllowNATFirewallTraffic))
	on("tun.latest", get(tun.Latest))
	on("tun.preflight", one(tun.Preflight))
	on("config.get", get(settings.Get))
	on("config.patch", two(func(value services.AppSettings, fields []string) (services.AppSettings, error) {
		current, err := settings.UpdateFields(value, fields)
		if err == nil && current.DisableExternalControl {
			a.revokeApproval()
		}
		return current, err
	}))
	on("config.autostart", one(settings.SetAutostart))
	on("config.autoconnect", one(settings.SetAutoStartEngine))
	on("config.path", get(settings.ConfigPath))
	on("config.migration", get(settings.MigrationStatus))
	on("config.import", zero(settings.MigrateLegacy))
	on("config.rollback", zero(settings.RollbackLegacyMigration))
	on("domains.list", zero(blocked.List))
	on("domains.remove", two(func(adapter, domain string) (any, error) { return nil, blocked.Remove(adapter, domain) }))
	on("domains.clear", zero(func() (any, error) { return nil, blocked.Clear() }))
	on("rulesets.entries", four(sets.Entries))
	on("rulesets.list", get(sets.List))
	on("rulesets.save", one(sets.Save))
	on("rulesets.refresh", one(sets.Update))
	a.registerUpdates(dependencies.updater)
}

type desktopServices struct {
	diagnostics *services.DiagnosticsService
	routing     *services.RoutingRuleService
	ruleSets    *services.RuleSetService
	mtu         *services.MTUService
	blocked     *services.BlockedDomainService
	updater     *services.UpdaterService
}

// The authenticated updater still verifies the signed manifest, payload and
// installer at launch. Never treat a path supplied by a WebView as authority.
func (a *Agent) registerUpdates(u *services.UpdaterService) {
	var mu sync.Mutex
	var artifact, path string
	a.router.register("update.check", zero(u.Check))
	a.router.register("update.progress", get(u.Progress))
	a.router.register("update.download", one(func(info services.ReleaseInfo) (string, error) {
		file, err := u.Download(info)
		if err != nil {
			return "", err
		}
		mu.Lock()
		defer mu.Unlock()
		artifact, path = control.NewID(), file
		return artifact, nil
	}))
	a.router.register("update.install", func(_ context.Context, _ control.Peer, r control.Request) (any, error) {
		var id string
		if err := params(r, &id); err != nil {
			return nil, err
		}
		mu.Lock()
		valid := id != "" && id == artifact
		file := path
		mu.Unlock()
		if !valid {
			return nil, control.Failure("stale", "安装包已失效，请重新下载")
		}
		return nil, u.InstallAndQuit(file)
	})
}
