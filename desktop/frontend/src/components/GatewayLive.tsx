import { Activity, ArrowDown, ArrowUp, Pause, Play } from "lucide-react";
import { memo, useEffect, useState } from "react";
import { useI18n } from "../i18n/i18n";
import { startSerialPoll } from "../platform/serialPoll";
import { appServices, type EngineSnapshot, type GatewayLivePath, type GatewayNIC, type GatewayServer } from "../platform/services";
import { IconAction } from "./ui/IconAction";
import { Segments } from "./ui/Segments";
import { Panel } from "./ui/Surfaces";
import "./gateway-live.css";

type Metric = "traffic" | "latency";
type Sample = GatewayLivePath & { sampledMs: number };
type Row = { path: Sample; samples: Sample[] };
type View = { status: "stopped" | "inactive" | "running" | "failed"; rows: Row[] };
const stopped: View = { status: "stopped", rows: [] };
const inactive: View = { status: "inactive", rows: [] };
const failed: View = { status: "failed", rows: [] };
const freshFor = 4000;
const historyWindow = 30000;
const key = (p: GatewayLivePath) => p.exit_id + "/" + (p.server_id ?? "") + "/" + p.if_index;

// Keep only samples received from the current TUN session. Re-reading the
// same Agent snapshot must not manufacture a new point on the graph.
function nextView(previous: View | undefined, snapshot: EngineSnapshot, exit?: string): View {
  if (snapshot.mode !== "tun" || !["running", "degraded"].includes(snapshot.phase)) return stopped;
  const paths = (snapshot.gateway_paths ?? []).filter(p => !exit || p.exit_id === exit);
  if (!paths.length) return inactive;
  const prior = new Map(previous?.rows.map(row => [key(row.path), row]));
  const now = Date.now();
  const rows: Row[] = paths.map(p => {
    const old = prior.get(key(p));
    const last = old?.path;
    // Parse each timestamp once, even with a full 30-sample history and two plots.
    const sampledMs = last && last.sampled_at === p.sampled_at ? last.sampledMs : Date.parse(p.sampled_at);
    if (snapshot.stale || p.state === "stale" || !Number.isFinite(sampledMs) || Math.abs(now - sampledMs) > freshFor) {
      if (old?.path.state === "stale") return old;
      return { path: { ...p, sampledMs, state: "stale" }, samples: [] };
    }
    // The Agent can correct counters at the same timestamp. Only unchanged,
    // still-in-window samples can reuse their rendered rows.
    if (old && last && last.sampled_at === p.sampled_at && last.state === p.state &&
      last.down_bps === p.down_bps && last.up_bps === p.up_bps && last.rtt_ms === p.rtt_ms &&
      last.tcp === p.tcp && last.udp === p.udp && old.samples[0]?.sampledMs > now - historyWindow) return old;
    const path = { ...p, sampledMs };
    const recent = old?.samples.filter(s => s.sampledMs > now - historyWindow && s.sampledMs < sampledMs) ?? [];
    return { path, samples: [...recent.slice(-29), path] };
  });
  if (previous && previous.rows.length === rows.length && rows.every((row, i) => row === previous.rows[i])) return previous;
  return { status: "running", rows };
}

function useLivePaths(paused: boolean, exit?: string) {
  const [view, setView] = useState<View>();
  useEffect(() => {
    if (paused) return;
    let current = true;
    let session: string | undefined;
    const stop = startSerialPoll(async () => {
      try {
        const snapshot = await appServices.engine.snapshot();
        if (!current) return;
        const sameSession = session !== undefined && session === snapshot.started_at;
        session = snapshot.started_at;
        setView(prior => nextView(sameSession ? prior : undefined, snapshot, exit));
      } catch {
        if (current) setView(failed);
      }
    }, 1000, { immediate: true });
    return () => { current = false; stop(); };
  }, [paused, exit]);
  // A hung IPC read must not leave old rates displayed as live.
  useEffect(() => {
    if (paused || !view?.rows.length) return;
    const expires = Math.min(...view.rows.filter(r => r.path.state !== "stale").map(r => r.path.sampledMs + freshFor));
    if (!Number.isFinite(expires)) return;
    const timeout = setTimeout(() => setView(current => current === view ? {
      ...view, rows: view.rows.map(row => row.path.sampledMs + freshFor <= expires
        ? { path: { ...row.path, state: "stale" }, samples: [] } : row),
    } : current), Math.max(0, expires - Date.now()));
    return () => clearTimeout(timeout);
  }, [paused, view]);
  return view;
}

function formatRate(bits: number) {
  if (bits >= 1e9) return (bits / 1e9).toFixed(2) + " Gbps";
  if (bits >= 1e6) return (bits / 1e6).toFixed(2) + " Mbps";
  if (bits >= 1e3) return (bits / 1e3).toFixed(1) + " Kbps";
  return Math.round(bits) + " bps";
}

const Trend = memo(function Trend({ samples, metric, max, span }: { samples: Sample[]; metric: Metric; max: number; span: number }) {
  // A common vertical scale lets the reader compare adapters. Break the line
  // when the window was hidden, the link went down or RTT was not sampled.
  const end = samples.length ? samples[samples.length - 1].sampledMs : 0;
  const series = (field: "down_bps" | "up_bps" | "rtt_ms") => {
    let last = 0;
    let latest = "";
    const d = samples.map(p => {
      const at = p.sampledMs;
      if (p.state === "offline" || (field === "rtt_ms" && !p.rtt_ms)) { last = 0; return ""; }
      const x = 2 + 117 * (1 - (end - at) / span);
      const y = 31 - 28 * p[field] / max;
      if (at === end) latest = `M${x},${y}h.1`;
      const move = at - last > 2500;
      last = at;
      return (move ? "M" : "L") + x + "," + y + (move ? "h.1" : "");
    }).join("");
    return <g className={`gw-series-${field}`}>
      <path d={d} data-metric={field} vectorEffect="non-scaling-stroke" />
      {latest && <path className="gw-last-sample" d={latest} vectorEffect="non-scaling-stroke" />}
    </g>;
  };
  return <svg aria-hidden="true" className="gw-trend" viewBox="0 0 122 34" preserveAspectRatio="none">
    <path className="gw-baseline" d="M0 31H122" vectorEffect="non-scaling-stroke" />
    {metric === "latency" ? series("rtt_ms") : <>{series("down_bps")}{series("up_bps")}</>}
  </svg>;
});

const LiveControls = memo(function LiveControls({ metric, setMetric, paused, pause }: {
  metric: Metric; setMetric: (metric: Metric) => void; paused: boolean; pause: (paused: boolean) => void;
}) {
  const { locale } = useI18n();
  const t = (zh: string, en: string) => locale === "en" ? en : zh;
  return <div className="gw-live-controls">
    <Segments<Metric> label={t("趋势指标", "Trend metric")} value={metric} items={[
      { value: "traffic", label: t("速率", "Traffic") }, { value: "latency", label: t("延迟", "Latency") },
    ]} onChange={setMetric} />
    <IconAction label={paused ? t("继续刷新", "Resume updates") : t("暂停刷新", "Pause updates")} onPress={() => pause(!paused)}>
      {paused ? <Play size={15} /> : <Pause size={15} />}
    </IconAction>
  </div>;
});

export const GatewayLive = memo(function GatewayLive({ exit, inventory, servers }: { exit?: string; inventory?: GatewayNIC[]; servers?: GatewayServer[] }) {
  const { locale } = useI18n();
  const t = (zh: string, en: string) => locale === "en" ? en : zh;
  const [paused, pause] = useState(false);
  const [metric, setMetric] = useState<Metric>("traffic");
  const [names, setNames] = useState<Map<number, string>>();
  const view = useLivePaths(paused, exit);
  const running = view?.status === "running";
  useEffect(() => {
    if (!running || inventory) return;
    let current = true;
    void appServices.adapters.list().then(links => {
      if (current) setNames(new Map((links ?? []).map(link => [link.if_index, link.name])));
    }).catch(() => undefined);
    return () => { current = false; };
  }, [running, inventory]);
  const title = t("实时线路", "Live paths");
  const states = {
    idle: t("空闲", "Idle"), connecting: t("连接中", "Connecting"), active: t("已连接", "Active"),
    degraded: t("部分中断", "Degraded"), offline: t("已断开", "Offline"), stale: t("数据已过期", "Stale"),
  };
  const rows = view?.rows ?? [];
  const current = rows.filter(r => r.path.state !== "stale" && r.path.state !== "offline");
  const total = (field: "down_bps" | "up_bps") => current.length ? formatRate(current.reduce((n, r) => n + r.path[field], 0)) : "—";
  const max = rows.reduce((n, row) => row.samples.reduce((m, p) => {
    if (p.state === "offline") return m;
    return metric === "traffic" ? Math.max(m, p.down_bps, p.up_bps) : Math.max(m, p.rtt_ms);
  }, n), 1);
  const span = rows.reduce((ms, row) => row.samples.length
    ? Math.max(ms, row.path.sampledMs - row.samples[0].sampledMs) : ms, 1000);
  const seconds = Math.round(span / 1000);
  return <Panel className="gateway-card gw-live" aria-label={title}>
    <header className="mp-heading">
      <h2><Activity size={17} aria-hidden="true" />{title}</h2>
      {running ? <LiveControls metric={metric} setMetric={setMetric} paused={paused} pause={pause} />
        : <p className="mp-note" role="status" data-state={view?.status}>
        {!view ? t("正在读取…", "Loading…") :
          view.status === "failed" ? t("无法读取线路，正在重试。", "Path data unavailable. Retrying.") :
          view.status === "inactive" ? t("当前 TUN 未启用此网关。", "This gateway is inactive in the current TUN session.") :
          t("配置网关分流或全局默认出口并启动 TUN 后可查看。", "Choose gateway rules or a global default and start TUN to view live paths.")}
      </p>}
    </header>
    {running && <>
      <div className="gw-live-summary">
        <span className="gw-total gw-download"><ArrowDown size={16} aria-hidden="true" />{t("下载", "Down")} <strong>{total("down_bps")}</strong></span>
        <span className="gw-total gw-upload"><ArrowUp size={16} aria-hidden="true" />{t("上传", "Up")} <strong>{total("up_bps")}</strong></span>
        <span className="mp-note" data-paused={paused}>{paused ? t("已暂停刷新", "Updates paused") :
          !current.length ? t("暂无可用的线路数据", "No current path data") :
          current.length < rows.length ? t("仅统计有最新数据的线路", "Totals use available paths") :
          t(`近 ${seconds} 秒 · 每秒刷新`, `Last ${seconds}s · Updated every second`)}</span>
      </div>
      <div className="gw-live-list" data-trend={metric}>
        {rows.map(({ path: p, samples }) => {
          const available = p.state !== "stale" && p.state !== "offline";
          const server = p.server_id && servers?.find(s => s.id === p.server_id);
          const name = inventory?.find(a => a.if_index === p.if_index)?.name ?? names?.get(p.if_index) ?? t("网卡 ", "Adapter ") + p.if_index;
          return <div className="gw-live-row" key={key(p)} data-state={p.state}>
            <div className="gw-live-name">
              <strong>{name}</strong>
              <span>{states[p.state]}</span>
              {p.server_id && <small>{server && (server.name || server.profile.endpoint) || p.server_id}</small>}
              {!exit && <small>{p.exit_id}</small>}
            </div>
            <Trend samples={samples} metric={metric} max={max} span={span} />
            <dl>
              <div><dt>{t("下载", "Down")}</dt><dd>{available ? formatRate(p.down_bps) : "—"}</dd></div>
              <div><dt>{t("上传", "Up")}</dt><dd>{available ? formatRate(p.up_bps) : "—"}</dd></div>
              <div><dt>RTT</dt><dd>{available && p.rtt_ms > 0 ? (p.rtt_ms < 0.1 ? "<0.1" : +p.rtt_ms.toFixed(1)) + " ms" : "—"}</dd></div>
              <div><dt>TCP / UDP</dt><dd>{available ? p.tcp + " / " + p.udp : "—"}</dd></div>
            </dl>
          </div>;
        })}
      </div>
      <p className="mp-note">{t("速率只统计网关流量。TCP / UDP 显示每条线路参与的连接和关联数。线路中断时优先由同一服务器的其他可用线路接续。",
        "Rates cover gateway traffic only. TCP / UDP counts streams and associations on each path. If a path drops, other available paths to the same server can take over.")}</p>
    </>}
  </Panel>;
});
