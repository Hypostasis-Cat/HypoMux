import type { AdapterView, AgentView, CompleteAppSettings, DiagnosticSnapshot, TrafficPoint } from "../platform/contracts";
import { createConnectionPreview } from "../pages/connectionPreview";
import { previewAdapterCount } from "./adapterCount";
import { previewNIC } from "./nicRates";

const mb = 1024 ** 2;
const iso = (at: number) => new Date(at).toISOString();

export function newAdapters(english: boolean): AdapterView[] {
  const devices = [
    { name: english ? "Ethernet" : "以太网", description: "Realtek PCIe 2.5GbE", address: "192.168.1.100", kind: "ethernet" },
    { name: "Wi-Fi", description: "Intel Wi-Fi 6E AX211", address: "192.168.2.101", source_ipv6: "2001:db8::20", ipv6_if_index: 11, kind: "wifi" },
    { name: english ? "USB tethering" : "USB 共享网络", description: "Remote NDIS", address: "172.20.10.2", kind: "ethernet" },
  ];
  return Array.from({ length: previewAdapterCount(devices.length) }, (_, index) => ({
    ...(devices[index] ?? {
      name: (english ? "Ethernet " : "以太网 ") + (index + 1),
      description: "USB 3.0 Gigabit Ethernet Adapter #" + (index + 1),
      address: "192.168." + (index + 1) + ".101", kind: "ethernet",
    }),
    id: "preview-" + index, prefix_length: 24, if_index: 10 + index, metric: 25 + index,
    dns_servers: [], automatic_metric: true, operational: true, weight: [3, 2, 1][index] ?? 1,
    selected: index < 2, allowed: index < 2,
  }));
}

export function diagnostics(links: AdapterView[]): DiagnosticSnapshot {
  const now = iso(Date.now());
  const mixed = new URLSearchParams(location.search).get("diagnostic") === "mixed";
  return { state: "completed", total: links.length, completed: links.length, target_ip: "192.0.2.42", completed_at: now,
    results: links.map(link => ({
      adapter_id: link.id, name: link.name, address: link.address, status: "available", loss_rate: 0,
      avg_latency_ms: [6, 14, 36][link.if_index - 10] ?? link.if_index, jitter_ms: 1.2, sent: 5, received: 5, target_ip: "192.0.2.42",
      source_ipv6: link.source_ipv6 ?? "", if_index: link.if_index, ipv6_if_index: link.ipv6_if_index,
      bound_tcp_ok: true, bound_tcp_detail: "", completed_at: now,
      checks: [
        { key: "ipv4_connectivity", level: "pass", detail: "TCP + TLS · " + link.address },
        ...(link.source_ipv6 ? [{
          key: "ipv6_connectivity", level: mixed ? "warn" : "pass",
          reason: mixed ? "local_ipv6_denied" : undefined,
          detail: mixed ? "[::1] TCP · WSAEACCES (10013)" : "TCP + TLS · " + link.source_ipv6,
        }] : []),
      ],
    })) };
}

// Re-read the fixture on each sample so a preview can follow a recovery
// without reloading the page or changing a real adapter.
function previewRecoveries(): AgentView["snapshot"]["link_recoveries"] {
  const rows: NonNullable<AgentView["snapshot"]["link_recoveries"]> = [];
  for (const [index, phase] of new URLSearchParams(location.search).getAll("recovery").entries()) {
    if (phase === "waiting" || phase === "recovering" || phase === "restored") {
      rows.push({ name: index === 0 ? "USB LAN" : `USB LAN ${index + 1}`, phase });
    }
  }
  return rows.length ? rows : undefined;
}

// The chart, per-link telemetry and connections all use the same in-memory clock.
export function createTraffic() {
  const created = Date.now();
  const params = new URLSearchParams(location.search);
  let failed = params.get("engine") === "failed";
  let waiting = params.get("engine") === "waiting_network";
  const cause = params.get("cause");
  let binding: AgentView["snapshot"]["binding_refresh"] = params.get("engine") === "reconnecting"
    ? cause === "retry" || cause === "dns" || cause === "waiting" ? cause : "ipv6"
    : undefined;
  const initial = !waiting && !failed && !binding && params.get("engine") !== "stopped";
  let start = initial ? created - 1578000 : 0;
  let latest = created - 61000;
  let bytes = initial ? 18.6 * 1024 ** 3 : 0;
  let sequence = 0;
  let activeProxy: AgentView["snapshot"]["active_proxy"];
  let history: TrafficPoint[] = [];
  const rows = createConnectionPreview().connections;
  const connections = (links: AdapterView[]) => {
    const selected = links.filter(link => link.selected);
    if (!start || !selected.length) return [];
    return rows.map((row, index) => ({
      ...row, adapter: selected[index % selected.length].name,
      started_at: iso(Math.max(start, Date.parse(row.started_at))),
    }));
  };
  function read(links: AdapterView[], settings: CompleteAppSettings): AgentView {
    const selected = links.filter(link => link.selected);
    const now = Date.now();
    const live = start > 0;
    if (live && settings.mode === "proxy") {
      activeProxy ??= { http_port: settings.http_port, socks_port: settings.socks_port, system_proxy_takeover: settings.system_proxy_takeover };
    }
    for (let at = Math.max(latest + 1000, now - 60000); live && at <= now; at += 1000) {
      const t = (at - created) / 1000;
      const distribution = selected.map(link => settings.weighted ? link.weight :
        1 + (link.if_index === 10 ? .9 : 0) + .25 * Math.sin(t / 3 + link.if_index * 3));
      const sum = distribution.reduce((sum, val) => sum + val, 0);
      const down = mb * selected.length / 2 * (96 + 27 * Math.cos(.21 * t) + 14 * Math.sin(.54 * t) + 7 * Math.cos(1.74 * t) + 4 * Math.sin(2.61 * t));
      const up = mb * selected.length / 2 * (25 + 6 * Math.sin(.3 * t) + 3 * Math.cos(.93 * t) + 1.3 * Math.cos(1.7 * t));
      const points = Object.fromEntries(selected.map((link, i) => [link.id, down * distribution[i] / sum]));
      const tun = settings.mode === "tun" ? { download_bps: down, upload_bps: up } : undefined;
      history.push({ at: iso(at), download_bps: down, upload_bps: up, links: points, nic: previewNIC(points, up, t), tun });
      if (at > created) bytes += down + up;
      latest = at;
    }
    history = history.slice(-61);
    const final = history.at(-1);
    const active = connections(links);
    const current = final?.download_bps ?? 0;
    const up = final?.upload_bps ?? 0;
    return { sequence: ++sequence, history: history.slice(), snapshot: {
      binding_refresh: binding,
      phase: waiting ? "waiting_network" : binding ? "starting" : failed ? "failed" : live ? "running" : "stopped",
      cleanup_pending: failed && params.get("cleanup") === "pending",
      link_recoveries: live ? previewRecoveries() : undefined,
      mode: settings.mode, strategy: settings.strategy, weighted: settings.weighted,
      scheduling_state: live && settings.strategy === "adaptive-throughput" ? "adapting" : undefined,
      active_proxy: activeProxy, started_at: start ? iso(start) : undefined, sampled_at: iso(now), core_connected: true, core_elevated: false,
      download_bps: current, upload_bps: up, connections: active.length, session_bytes: bytes, nic: final?.nic, tun: final?.tun,
      adapters: live ? selected.map(link => {
        const share = (final?.links[link.id] ?? 0) / (current || 1);
        return { id: link.id, download_bps: share * current, upload_bps: share * up,
          scheduling: {sample_age_ms: 1000, allocation_share: share, active_downloads: 3,
            activity: {downloading: 2, pending: 1}},
          connections: active.filter(row => row.adapter === link.name).length,
          bytes_down: bytes * share * .8, bytes_up: bytes * share * .2, health_state: "healthy" };
      }) : [],
    } };
  }
  return {
    read, connections,
    setRunning(on: boolean) {
      waiting = false;
      failed = false;
      binding = undefined;
      activeProxy = undefined;
      start = on ? Date.now() : 0;
      latest = start - 1000;
      bytes = 0;
      history = [];
    },
  };
}
