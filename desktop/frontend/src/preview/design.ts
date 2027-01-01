import { appServices } from "../platform/services";
import { cachedLocale } from "../i18n/i18n";
import { desktopPlatform } from "../platform/desktop";
import type { CompleteAppSettings, GatewayReply, NATDetectionResult, RoutingSnapshot } from "../platform/contracts";
import { emptySettings } from "../pages/preferences/usePreferences";
import { isRemoteExit, matchesTarget, remoteTargets } from "../state/multipath";
import { createTraffic, diagnostics, newAdapters } from "./traffic";
import { designPreviewEnabled } from "./enabled";
import { previewUpdater } from "./updater";
import { previewMultipath } from "./multipath";

const delay = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms));

// Loaded before the first render, in the opt-in development tab only.
export function installDesignPreview() {
  if (!designPreviewEnabled()) return;
  const en = cachedLocale() === "en";
  let links = newAdapters(en);
  const traffic = createTraffic();
  const steamSampleAt = new Date().toISOString();
  const query = new URLSearchParams(location.search);
  const tunPreview = query.get("tun") === "1";
  const changedPairing = query.get("multipath") === "changed";
  const multipathPreview = changedPairing || query.get("multipath") === "1";
  let settings: CompleteAppSettings = {
    ...emptySettings, language: en ? "en" : "zh",
    mode: tunPreview ? "tun" : "proxy", strategy: tunPreview ? "round-robin" : "adaptive-throughput",
    selected_adapter_ids: links.filter(link => link.selected).map(link => link.id),
  };
  const liveGateway = query.get("gateway") === "live";
  const livePool = liveGateway && query.get("pool") === "1";
  const read = () => {
    const view = traffic.read(links, settings);
    const { snapshot } = view;
    const active = gateway.servers?.find(item => item.id === "gw_00000000000000000001");
    if (liveGateway && active && snapshot.phase === "running" && snapshot.mode === "tun") {
      const pool = gateway.servers?.filter(item => active.fallback_ids?.includes(item.id)) ?? [];
      snapshot.gateway_paths = [active, ...pool].flatMap(server => server.adapters.map(({ if_index }, index) => {
        const adapter = snapshot.adapters?.find(a => a.id === links.find(l => l.if_index === if_index)?.id);
        const idle = server !== active;
        return {
          exit_id: active.exit_id, server_id: pool.length ? server.id : undefined, if_index, state: idle ? "idle" : index ? "degraded" : "active",
          down_bps: idle ? 0 : Math.round((adapter?.download_bps ?? 0) * 8),
          up_bps: idle ? 0 : Math.round((adapter?.upload_bps ?? 0) * 8),
          rtt_ms: idle ? 0 : (index ? 48 : 16) + Math.round(5 * Math.cos(Date.now() / 900 + index)),
          tcp: idle ? 0 : index ? 2 : 3, udp: idle ? 0 : 1, sampled_at: snapshot.sampled_at,
        };
      }));
    }
    return view;
  };
  let report = diagnostics(links);
  let diagnosticRun = 0;
  let nat: NATDetectionResult = { state: "idle" };
  let mtuRun = 0;
  const mtuValues = new Map<string, number>();
  const mtuInfo = (id: string) => {
    const link = links.find(link => link.id === id);
    return {
      adapter_id: id, guid: id, if_index: link?.if_index ?? 0, address: link?.address ?? "",
      current: mtuValues.get(id) ?? 1500, original: mtuValues.has(id) ? 1500 : undefined,
    };
  };
  let operation = 0;
  const toggle = async (start: boolean) => {
    const request = ++operation;
    await delay(640);
    if (operation === request) traffic.setRunning(start);
    return read().snapshot;
  };
  let gateway: GatewayReply = multipathPreview ? { state: "error", error: "plan" } : { state: "ok", revision: "empty", servers: [] };
  let nextServer = 0;
  const newServerID = () => "gw_" + (++nextServer).toString(16).padStart(20, "0");
  if (liveGateway) gateway = { state: "ok", revision: "preview-live",
    servers: [en ? "Singapore" : "新加坡", en ? "Tokyo" : "东京", en ? "Frankfurt" : "法兰克福"].map((name, i) => {
      const id = newServerID();
      return { id, exit_id: "remote_" + id, name,
        ...(livePool && i === 0 ? { bonding_mode: "latency" as const, server_selection: "smart" as const, fallback_ids: ["gw_00000000000000000003"] } : {}),
        profile: { version: 3, target: "dual", endpoint: ["8.8.8.8", "9.9.9.9", "1.1.1.1"][i] + ":7443", certificate: "preview" },
        adapters: links.filter(a => a.selected).slice(0, i === 1 ? 1 : 2)
          .map(a => ({ if_index: a.if_index, source_ipv4: a.address, transport: i === 1 ? "tcp" : "auto" })),
      };
    }),
  };
  const outbounds = () => [
    { id: "aggregation", label: en ? "Aggregation" : "多网卡聚合" },
    { id: "direct", label: en ? "Direct" : "直连" },
    { id: "reject", label: en ? "Reject" : "拒绝连接" },
    ...links.filter(link => link.allowed || link.selected).map(link => ({ id: "nic_" + link.id, label: link.name })),
    ...(multipathPreview ? [{ id: "remote_ab", label: "remote_ab", target: "1.1.1.1:443" }] : []),
    ...(gateway.servers ?? []).map(({ exit_id, name, profile }) => ({
      id: exit_id, label: name ? name + " · " + profile.endpoint : profile.endpoint, target: profile.target,
    })),
  ];
  let pairedTargets = remoteTargets(outbounds());
  let routingVersion = 0;
  let routes: RoutingSnapshot = {
    revision: "preview-0",
    rules: [
      { match_type: "process", value: "msedge.exe", outbound: "aggregation" },
      { match_type: "domain", value: "example.com", outbound: "direct" },
      { match_type: "ip", value: "192.168.0.0/16", outbound: "direct" },
      { match_type: "process", value: "Discord.exe", outbound: "aggregation" },
      ...Array.from({ length: Math.min(500, Number(query.get("extraRules"))) }, (_, i) => ({
        match_type: "process", value: `sample-${i}.exe`, outbound: "aggregation",
      })),
      ...(liveGateway ? [{ match_type: "process", value: "steam.exe", outbound: "remote_gw_00000000000000000001", remote_target: "dual" }] : []),
      ...(changedPairing ? [
        { match_type: "process", value: "sample.exe", outbound: "remote_ab", remote_target: "1.1.1.1:8443" },
        { match_type: "domain", value: "lab.example", outbound: "remote_ab", remote_target: "1.1.1.1:443" },
        { match_type: "ip", value: "1.1.1.1/32", outbound: "remote_ab", remote_target: "1.1.1.1:443" },
      ] : []),
    ],
    match_order: ["process", "domain", "ip"], restart_required: false,
    outbounds: outbounds(),
  };
  const processes = ["cs2.exe", "msedge.exe", "Discord.exe", "steam.exe", "OneDrive.exe"];
  const services: { [K in keyof typeof appServices]?: Partial<typeof appServices[K]> } = {
    updater: previewUpdater(en),
    multipath: previewMultipath(),
    gateway: {
      setup: async request => {
        if (request.action === "inspect") return { ...gateway, inventory: links.filter(a => a.selected || a.allowed)
          .map(a => ({ name: a.name, if_index: a.if_index, source_ipv4: a.address })) };
        await delay(280);
        const servers = gateway.servers ?? [];
        if (request.action === "identity") {
          if (servers.some(s => s.profile.endpoint === request.profile.endpoint && s.profile.target === request.profile.target
            && s.profile.certificate === request.profile.certificate)) return { state: "error", error: "duplicate" };
          return { state: "ok", device: "ZGVtby1vbmx5" };
        }
        if ("revision" in request && request.revision !== gateway.revision) return { state: "error", error: "conflict" };
        const write = (next: typeof servers) => {
          gateway = { state: "ok", revision: "preview-" + (++routingVersion), servers: next };
          pairedTargets = remoteTargets(outbounds());
          return { state: "ok" as const, revision: gateway.revision };
        };
        if (request.action === "delete" || request.action === "rename" || request.action === "clear_fallbacks") {
          const selected = servers.find(s => s.id === request.server_id);
          if (!selected) return { state: "error", error: "conflict" };
          if (request.action === "rename") return write(servers.map(s => s === selected ? { ...s, name: request.name } : s));
          if (request.action === "clear_fallbacks") {
            if (!selected.fallback_ids?.length) return { state: "error", error: "conflict" };
            return write(servers.map(s => s === selected ? { ...s, server_selection: "fixed" as const, fallback_ids: [] } : s));
          }
          if (routes.rules?.some(r => r.outbound === selected.exit_id) || settings.default_outbound === selected.exit_id ||
            servers.some(s => s.fallback_ids?.includes(selected.id))) return { state: "error", error: "in_use" };
          return write(servers.filter(s => s !== selected));
        }
        const paths = request.adapters.map(({ if_index, transport }, i) => ({
          if_index, transport: transport === "split" ? "tcp" as const : transport === "auto" ? i ? "tcp" as const : "quic" as const : transport,
          quic_ready: request.profile.version !== 1 && transport !== "tcp",
          rtt_ms: i ? 24 : 16, kbps: i ? 9380 : 12030,
        }));
        if (request.action === "verify") return { state: "ok", paths };
        const id = request.server_id ?? newServerID();
        const previous = servers.find(s => s.id === id);
        const updated = { id, exit_id: "remote_" + id, name: request.name, profile: request.profile, adapters: request.adapters,
          bonding_mode: request.bonding_mode ?? previous?.bonding_mode,
          server_selection: request.server_selection ?? previous?.server_selection,
          fallback_ids: request.server_selection ? request.fallback_ids : previous?.fallback_ids };
        const next = request.server_id ? servers.map(s => s.id === id ? updated : s) : [...servers, updated];
        return { ...write(next), exit_id: updated.exit_id, paths };
      },
    },
    adapters: {
      list: async () => links,
      refresh: async () => { await delay(480); return links; },
      allow: async (id, allowed) => links = links.map(link => link.id === id ? { ...link, allowed } : link),
      saveSelected: async ids => {
        await delay(260);
        settings = { ...settings, selected_adapter_ids: ids };
        return links = links.map(link => ({ ...link, selected: ids.includes(link.id), allowed: link.allowed || ids.includes(link.id) }));
      },
      save: async (mode, weighted, next, strategy) => {
        await delay(260);
        links = next.map(link => ({ ...link, allowed: link.selected || links.find(a => a.id === link.id)?.allowed }));
        settings = { ...settings, mode, weighted, strategy, selected_adapter_ids: links.filter(link => link.selected).map(link => link.id) };
        return links;
      },
    },
    engine: {
      view: async () => read(),
      wait: async () => { await delay(950); return read(); },
      snapshot: async () => read().snapshot,
      start: () => toggle(true),
      stop: () => toggle(false),
      connections: async () => ({
        ...read().snapshot, connections: traffic.connections(links),
      }),
      hotspotAdapters: async () => links.map(link => ({ ...link, status: "up", upstream: link.selected })),
      hotspotStatus: async () => ({
        state: "stopped", ssid: "", band: "auto", clients: 0, shared_adapter: "", sharing_verified: false, ready: false,
      }),
      hotspotPreferences: async () => ({ ssid: "HypoMux", password: "", band: "auto" }),
      steamCDNStatus: async () => ({
        available: true, enabled: !!settings.steam_cdn_enabled, probing: 0, replacements: 0, fallbacks: 0, entries: [],
        region_supported: true, region_target: 170,
        region: {
          state: "ready", latest: 33, target: 170, latest_at: steamSampleAt,
          regions: [
            {cell: 170, name: "cn_zhengzhou", samples: 8, runs: 3, median_mbps: 304.2, seen: steamSampleAt},
            {cell: 33, name: "cn_hongkong", samples: 5, runs: 2, median_mbps: 201.6, seen: steamSampleAt},
          ],
        },
      }),
      setSteamCDNEnabled: async enabled => settings = { ...settings, steam_cdn_enabled: enabled },
    },
    settings: {
      get: async () => settings,
      configPath: async () => en ? "Demo · in memory" : "预览 · 仅保存在内存中",
      migrationStatus: async () => ({ legacy_found: false, applied: false, legacy_path: "", message: "" }),
      update: async (next, fields) => settings = { ...settings, ...Object.fromEntries(fields.map(key => [key, next[key as keyof CompleteAppSettings]])) },
      setAutostart: async autostart => settings = { ...settings, autostart },
      setAutoStartEngine: async auto_start_engine => settings = { ...settings, auto_start_engine },
    },
    diagnostics: {
      latest: async () => report,
      run: async ids => {
        const run = ++diagnosticRun;
        const selected = links.filter(link => ids.includes(link.id));
        report = { ...diagnostics([]), state: "running", run_id: String(run), completed_at: undefined, total: selected.length };
        await delay(850);
        if (run === diagnosticRun) report = { ...diagnostics(selected), run_id: String(run) };
        return report;
      },
      cancel: async () => {
        ++diagnosticRun;
        return report = { ...report, state: "cancelled", completed_at: new Date().toISOString() };
      },
      logs: async () => ({ path: "", max_sessions: 0, max_bytes: 0, sessions: [] }),
      natLatest: async () => nat,
      runNAT: async id => {
        const selected = links.find(link => link.id === id);
        const run: NATDetectionResult = {
          state: "running", adapter_id: id, name: selected?.name, address: selected?.address,
          started_at: new Date().toISOString(),
        };
        nat = run;
        await delay(1000);
        if (nat === run) nat = {
          ...run, state: "completed", nat_type: "full_cone", public_endpoint: "203.0.113.18:52144",
          mapping_behavior: "endpoint_independent", filtering_behavior: "endpoint_independent",
          server: "stun.example.com:3478", completed_at: new Date().toISOString(), duration_ms: 1000,
        };
        return nat;
      },
      cancelNAT: async () => {
        if (nat.state === "running") nat = { ...nat, state: "cancelled", completed_at: new Date().toISOString() };
        return nat;
      },
      natServers: async () => ({ selected_id: "demo", servers: [{ id: "demo", name: "STUN", address: "stun.example.com:3478", built_in: true }] }),
      natFirewallState: async () => ({ supported: false, enabled: false, allowed: false }),
    },
    routing: {
      checkProxyPort: async () => { await delay(200); return 3; },
      probeProxy: async edit => {
        await delay(350);
        const udp = !edit.delete && edit.protocol === "http" ? "unsupported" : !edit.delete && edit.tcp_only ? "disabled" : "ok";
        return { port: { status: "ok", ms: 3 }, tcp: { status: "ok", ms: 86 }, udp: { status: udp, ms: udp === "ok" ? 32 : 0 } };
      },
      saveProxy: async (edit, revision) => {
        if (revision !== routes.revision) throw new Error(en ? "Reload routing rules." : "请重新加载规则。");
        const proxies = [...(routes.proxies ?? [])];
        const index = proxies.findIndex(p => p.id === edit.id);
        const prefix = "proxy_" + edit.id + "_";
        const bound = !!edit.id && (settings.default_outbound?.startsWith(prefix) || routes.rules?.some(r => r.outbound.startsWith(prefix)));
        if (edit.delete) {
          if (bound || index < 0) throw new Error(en ? "Proxy still in use." : "代理仍被规则引用。");
          proxies.splice(index, 1);
        } else {
          const { password, ...spec } = edit;
          const id = edit.id || crypto.randomUUID().replace(/-/g, "").slice(0, 24);
          if (proxies.some(p => p.id !== id && p.name === spec.name)) throw new Error(en ? "Duplicate name." : "代理名称重复。");
          const item = { ...spec, id, has_password: !!(edit.username && (password || proxies[index]?.has_password)) };
          if (index < 0) proxies.push(item); else proxies[index] = item;
        }
        routes = { ...routes, proxies, outbounds: outbounds(), revision: `preview-${++routingVersion}` };
        routes.published = !!bound && tunPreview && read().snapshot.phase === "running" && !routes.restart_required;
        return routes;
      },
      snapshot: async () => ({ ...routes, outbounds: outbounds() }),
      listProcesses: async () => [],
      listProcessChoices: async () => processes.map(name => ({ name })),
      validate: async (rule, rules) => {
        if (isRemoteExit(rule.outbound)) {
          const target = pairedTargets.get(rule.outbound);
          if (!rule.disabled && !matchesTarget(rule, target)) return {
            rule, valid: false, duplicate: false, message: en ? "Reselect the paired exit." : "请重选配对出口。",
          };
          if (!rule.disabled && rule.match_type === "ip" && target?.address === "public" && rule.value.includes(":")) {
            return { rule, valid: false, duplicate: false, message: en ? "Choose a dual-stack gateway for IPv6." : "IPv6 规则需要双栈网关。" };
          }
          const normalized = (value: string) => rule.match_type === "ip"
            ? value.includes("/") ? value : value + (value.includes(":") ? "/128" : "/32") : value.trim().toLowerCase();
          const value = normalized(rule.value);
          const duplicate = rules.some(item => item.match_type === rule.match_type && normalized(item.value) === value);
          return { rule: { ...rule, value }, duplicate, valid: !!value && !duplicate,
            message: duplicate ? (en ? "Edit the existing rule." : "请编辑已有规则。") : "" };
        }
        return { rule, valid: !!rule.value, duplicate: rules.some(existing => existing.value === rule.value) };
      },
      previewBatch: async (match_type, values, outbound) => ({
        items: values.map(input => ({ input, status: "add", rule: { value: input, match_type, outbound } })),
        add_count: values.length, invalid_count: 0, duplicate_count: 0, conflict_count: 0,
      }),
      save: async (rules, match_order, revision) => {
        if (revision !== routes.revision) {
          throw new Error(en ? "Rules changed. Reload and review the latest version." : "分流规则已变化，请重新载入并核对。");
        }
        if (rules.some(rule => !rule.disabled && isRemoteExit(rule.outbound) && !matchesTarget(rule, pairedTargets.get(rule.outbound)))) {
          throw new Error(en ? "Reselect the paired exit." : "请重选配对出口。");
        }
        routes = { ...routes, rules, match_order, outbounds: outbounds(), revision: `preview-${++routingVersion}` };
        if (multipathPreview) {
          routes.restart_required = rules.some(rule => rule.outbound === "remote_ab" && !rule.disabled);
          routes.restart_reason = routes.restart_required ? "remote_exit" : undefined;
        } else {
          const dns = rules.some(rule => !rule.disabled && (rule.dns_server || (rule.dns_query_type && rule.dns_query_type !== "both")));
          routes.restart_required = dns;
          routes.restart_reason = dns ? "dns_server_changed" : undefined;
        }
        routes.published = tunPreview && read().snapshot.phase === "running" && !routes.restart_required;
        return routes;
      },
    },
    blockedDomains: { list: async () => ({ enabled: false, use_expiry: true, entries: [] }) },
    ruleSets: { list: async () => ({ revision: "preview", sets: [] }) },
    mtu: {
      current: async id => mtuInfo(id),
      detect: async (id, target) => {
        const request = ++mtuRun;
        await delay(1050);
        if (request !== mtuRun) throw new Error("Cancelled");
        const info = mtuInfo(id);
        return { ...info, target, recommended: 1492, at_limit: info.current === 1492, tested_at: new Date().toISOString() };
      },
      cancel: async () => { ++mtuRun; },
      apply: async id => { mtuValues.set(id, 1492); return mtuInfo(id); },
      restore: async id => { mtuValues.delete(id); return mtuInfo(id); },
    },
    tun: { preflight: async ids => ({
      ready: true, confirmation_id: "design-preview", selected_adapter_ids: ids, checked_at: new Date().toISOString(), host_elevated: false,
      privilege_broker_available: true, engine_available: true, sing_box_available: true, wfp_ready: true,
      strict_route_requested: true, effective_strict_route: true, shared_gateway_risks: [], network_risks: [], issues: [],
    }) },
  };
  // Unsupported commands (system settings, files, installations) never reach the host.
  const unavailable = async () => { throw new Error(en ? "Available in the desktop app" : "请在桌面端使用此操作"); };
  for (const group of Object.keys(appServices) as (keyof typeof appServices)[]) {
    const api = appServices[group];
    Object.assign(api, Object.fromEntries(Object.keys(api).map(key => [key, unavailable])), services[group]);
  }
  const noop = async () => {};
  Object.assign(desktopPlatform, {
    showStartup: noop, isMaximised: async () => false, toggleMaximise: noop, minimise: noop, close: noop,
    setWindowAppearance: async () => ({ applied: false, fallback: true }),
  });
}
