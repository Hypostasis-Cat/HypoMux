import { Call } from "@wailsio/runtime";
import type * as T from "./contracts";

export type * from "./contracts";

const bridge = "github.com/Hypostasis-Cat/HypoMux/desktop/internal/ui.Bridge.Invoke";
const appearance = "github.com/Hypostasis-Cat/HypoMux/desktop/internal/appearance.AppearanceService";

// One transport for the entire UI. Only the Go bridge can issue a request
// on the local pipe. A failed write is never silently replayed.
async function invoke<Result>(method: string, ...params: unknown[]): Promise<Result> {
  const reply = await Call.ByName(bridge, method, JSON.stringify(params));
  if (typeof reply !== "string") throw new Error("Invalid response from HypoMux");
  return JSON.parse(reply) as Result;
}

export async function withServiceTimeout<T>(
  request: Promise<T>,
  timeoutMs: number,
  operation: string,
): Promise<T> {
  let timer: number | undefined;
  const timeout = new Promise<never>((_, reject) => {
    timer = window.setTimeout(() => {
      reject(new Error(`${operation} (${Math.ceil(timeoutMs / 1000)}s)`));
    }, timeoutMs);
  });
  try {
    return await Promise.race([request, timeout]);
  } finally {
    if (timer !== undefined) window.clearTimeout(timer);
  }
}

export const appServices = {
  gateway: {
    setup: (request: T.GatewayRequest) => invoke<T.GatewayReply>("gateway.setup", request),
  },
  multipath: {
    status: () => invoke<T.MultipathStatus>("multipath.status"),
    start: (request: T.MultipathRequest) => invoke<T.MultipathStatus>("multipath.start", request),
    stop: () => invoke<T.MultipathStatus>("multipath.stop"),
  },
  transfers: {
    usage: () => invoke<Record<string, T.LinkUsage>>("local.usage"),
    start: (url: string, adapters: string[], compare: boolean, probeAlternate = false) =>
      invoke<T.TransferStatus>("transfer.start", { url, adapters, compare, probe_alternate: probeAlternate }),
    status: () => invoke<T.TransferStatus>("transfer.status"),
    action: (action: string) => invoke<T.TransferStatus>("transfer.action", action),
  },
  adapters: {
    list: () => invoke<T.AdapterView[] | null>("adapters.list"),
    refresh: () => invoke<T.AdapterView[] | null>("adapters.refresh"),
    save: (mode: string, weighted: boolean, adapters: T.AdapterView[], strategy?: string) =>
      strategy
        ? invoke<T.AdapterView[] | null>("adapters.schedule", mode, strategy, adapters)
        : invoke<T.AdapterView[] | null>("adapters.save", mode, weighted, adapters),
    allow: (id: string, allowed: boolean) => invoke<T.AdapterView[]>("adapters.allow", id, allowed),
    saveSelected: (ids: string[]) => invoke<T.AdapterView[]>("adapters.select", ids),
  },
  engine: {
    hotspotAdapters: () => invoke<T.HotspotAdapter[]>("hotspot.adapters"),
    saveHotspotPreferences: (config: T.HotspotConfig) => invoke<void>("hotspot.preferences.save", config),
    hotspotPreferences: () => invoke<T.HotspotConfig>("hotspot.preferences"),
    hotspotSessionConfig: (id: string) => invoke<T.HotspotConfig>("hotspot.session", id),
    hotspotStatus: () => invoke<T.HotspotStatus>("hotspot.status"),
    startHotspot: (config: T.HotspotConfig) => invoke<T.HotspotStatus>("hotspot.start", config),
    stopHotspot: () => invoke<T.HotspotStatus>("hotspot.stop"),
    steamCDNStatus: (reset = false) => reset ? invoke<T.SteamCDNStatus>("steam.reset") : invoke<T.SteamCDNStatus>("steam.status"),
    setSteamCDNEnabled: (enabled: boolean) => invoke<T.CompleteAppSettings>("steam.enable", enabled),
    snapshot: () => invoke<T.EngineSnapshot>("state.get"),
    view: () => invoke<T.AgentView>("state.view"),
    wait: (sequence: number, previousAgentID?: string) => previousAgentID
      ? invoke<T.AgentView>("state.wait", sequence, previousAgentID)
      : invoke<T.AgentView>("state.wait", sequence),
    connections: () => invoke<T.ConnectionListSnapshot>("connections.list"),
    start: (mode: string, confirmationID?: string) => confirmationID
      ? invoke<T.EngineSnapshot>("network.start", mode, confirmationID)
      : invoke<T.EngineSnapshot>("network.start", mode),
    stop: () => invoke<T.EngineSnapshot>("network.stop"),
    repairWfp: () => invoke<T.WFPRepairResult>("maintenance.wfp"),
  },
  routing: {
    snapshot: () => invoke<T.RoutingSnapshot>("routing.get"),
    saveProxy: (edit: T.ProxyEdit, revision: string) => invoke<T.RoutingSnapshot>("routing.proxy.save", edit, revision),
    probeProxy: (edit: T.ProxyEdit) => invoke<T.ProxyReport>("routing.proxy.probe", edit),
    checkProxyPort: (address: string, port: number) => invoke<number>("routing.proxy.check", address, port),
    validate: (rule: T.RoutingRule, existing: T.RoutingRule[]) =>
      invoke<T.RoutingValidation>("routing.validate", rule, existing),
    previewBatch: (type: string, values: string[], outbound: string, existing: T.RoutingRule[]) =>
      invoke<T.RoutingBatchPreview>("routing.preview", type, values, outbound, existing),
    save: (rules: T.RoutingRule[], order: string[] = ["process", "domain", "ip"], revision: string) => {
      if (!revision?.trim()) return Promise.reject(new Error("Reload the routing rules before saving."));
      return invoke<T.RoutingSnapshot>("routing.save", rules, order, revision);
    },
    listProcesses: () => invoke<string[] | null>("routing.processes"),
    listProcessChoices: () => invoke<T.RunningProcess[] | null>("routing.choices"),
    importRules: () => invoke<T.RoutingDraft | null>("routing.import"),
    exportRules: (rules: T.RoutingRule[], order: string[] = ["process", "domain", "ip"]) =>
      invoke<string>("routing.export", rules, order),
  },
  mtu: {
    current: (id: string) => invoke<T.MTUInfo>("mtu.current", id),
    detect: (id: string, target: string) => invoke<T.MTUResult>("mtu.detect", id, target),
    cancel: () => invoke<void>("mtu.cancel"),
    apply: (id: string) => invoke<T.MTUInfo>("mtu.apply", id),
    restore: (id: string) => invoke<T.MTUInfo>("mtu.restore", id),
  },
  diagnostics: {
    latest: () => invoke<T.DiagnosticSnapshot>("diagnostics.latest"),
    run: (ids: string[]) => invoke<T.DiagnosticSnapshot>("diagnostics.run", ids),
    cancel: () => invoke<T.DiagnosticSnapshot>("diagnostics.cancel"),
    logs: () => invoke<T.SupportLogSnapshot>("diagnostics.logs"),
    exportLogs: () => invoke<string>("diagnostics.export"),
    openLogDirectory: () => invoke<void>("diagnostics.directory"),
    natLatest: () => invoke<T.NATDetectionResult>("nat.latest"),
    runNAT: (adapterID: string, serverID: string) => invoke<T.NATDetectionResult>("nat.run", adapterID, serverID),
    cancelNAT: () => invoke<T.NATDetectionResult>("nat.cancel"),
    natServers: () => invoke<T.NATServerSnapshot>("nat.servers"),
    selectNATServer: (id: string) => invoke<T.NATServerSnapshot>("nat.select", id),
    addNATServer: (name: string, address: string) => invoke<T.NATServerSnapshot>("nat.add", name, address),
    removeNATServer: (id: string) => invoke<T.NATServerSnapshot>("nat.remove", id),
    resetNATServers: () => invoke<T.NATServerSnapshot>("nat.reset"),
    natFirewallState: () => invoke<T.NATFirewallState>("nat.firewall"),
    allowNATFirewallTraffic: () => invoke<T.NATFirewallState>("nat.allow"),
  },
  tun: {
    latest: () => invoke<T.TunPreflightSnapshot>("tun.latest"),
    preflight: (ids: string[]) => invoke<T.TunPreflightSnapshot>("tun.preflight", ids),
  },
  settings: {
    get: () => invoke<T.CompleteAppSettings>("config.get"),
    update: (settings: Partial<T.CompleteAppSettings>, fields: string[]) =>
      invoke<T.CompleteAppSettings>("config.patch", Object.fromEntries(
        fields.map(field => [field, settings[field as keyof T.CompleteAppSettings]]),
      ), fields),
    setAutostart: (enabled: boolean) => invoke<T.CompleteAppSettings>("config.autostart", enabled),
    setAutoStartEngine: (enabled: boolean) => invoke<T.CompleteAppSettings>("config.autoconnect", enabled),
    configPath: () => invoke<string>("config.path"),
    migrationStatus: () => invoke<T.ConfigMigrationStatus>("config.migration"),
    migrateLegacy: () => invoke<T.CompleteAppSettings>("config.import"),
    rollbackLegacy: () => invoke<T.CompleteAppSettings>("config.rollback"),
  },
  appearance: {
    load: () => Call.ByName(appearance + ".Load") as Promise<string>,
    save: (payload: string) => Call.ByName(appearance + ".Save", payload) as Promise<string>,
  },
  blockedDomains: {
    list: () => invoke<T.BlockedDomainSnapshot>("domains.list"),
    remove: (adapter: string, domain: string) => invoke<void>("domains.remove", adapter, domain),
    clear: () => invoke<void>("domains.clear"),
  },
  updater: {
    check: () => invoke<T.UpdateCheckResult>("update.check"),
    download: (release: T.ReleaseInfo) => invoke<string>("update.download", release),
    redownload: (release: T.ReleaseInfo) => invoke<string>("update.redownload", release),
    installAndQuit: (artifact: string) => invoke<void>("update.install", artifact),
    progress: () => invoke<T.UpdateProgress>("update.progress"),
  },
  ruleSets: {
    entries: (id: string, query: string, offset: number, limit: number) =>
      invoke<T.RuleSetEntries>("rulesets.entries", id, query, offset, limit),
    list: () => invoke<T.RuleSetSnapshot>("rulesets.snapshot"),
    lookup: (target: string, revision: string) => invoke<T.RuleSetLookup>("rulesets.lookup", target, revision),
    save: (sets: T.RuleSet[], revision: string) => invoke<T.RuleSetSnapshot>("rulesets.save", sets, revision),
    update: (id: string, revision: string) => invoke<T.RuleSetSnapshot>("rulesets.refresh", id, revision),
  },
};
