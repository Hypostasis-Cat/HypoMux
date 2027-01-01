import { Hint } from "../ui/Hint";
import { IconAction } from "../ui/IconAction";
import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { AnimatePresence, m, useIsPresent } from "motion/react";
import { contentTween, motionTiming, useMotionMode } from "../../theme/motion";
import { Button, Chip, Spinner, Tabs } from "@heroui/react";
import { ChartSpline, Clock3, Network, Power, RotateCcw, ShieldAlert, X } from "lucide-react";
import { useI18n } from "../../i18n/i18n";
import type { BindingRefresh, TrafficPoint } from "../../platform/contracts";
import type { EnginePhase } from "../../state/useEngineState";
import { Rate } from "./ThroughputDisplay";
import { TrafficGraph } from "./TrafficGraph";
import type { RateSource } from "./timeline";
import type { Interface } from "./InterfaceGlyph";
import { NetworkStack } from "./NetworkStack";
import { QuickStart } from "./QuickStart";
import { Segments } from "../ui/Segments";
import { Panel } from "../ui/Surfaces";
import { usePageActive } from "../shell/PageActivity";

type Controls = {
  phase: EnginePhase;
  links: readonly Interface[];
  rateSource: RateSource;
  tunMode?: boolean;
  onRateSourceChange: (source: RateSource) => void;
  download?: number;
  upload?: number;
  startedAt?: string;
  history?: TrafficPoint[];
  transitioning: boolean;
  telemetryUnavailable?: boolean;
  cleanupPending?: boolean;
  bindingRefresh?: BindingRefresh;
  onToggle: () => void;
  mode?: ReactNode;
  strategy?: ReactNode;
  summary?: ReactNode;
};

function MonitorView({ children }: { children: ReactNode }) {
  const present = useIsPresent();
  return <m.div className="monitor-view" inert={!present} aria-hidden={present ? undefined : true}
    initial={{ opacity: 0, y: 8, scale: .99 }} animate={{ opacity: 1, y: 0, scale: 1 }}
    transition={contentTween}
    exit={{ opacity: 0, y: -4, scale: .992, transition: { duration: motionTiming.fade / 1000 } }}>
    {children}
  </m.div>;
}

function Monitor({ live, children }: { live: boolean; children: ReactNode }) {
  const viewport = useRef<HTMLDivElement>(null);
  const height = useRef(0);
  const motion = useMotionMode();
  useLayoutEffect(() => {
    const node = viewport.current;
    if (!node || motion !== "standard") return;
    // Remember the last painted size, including resizes and interrupted transitions.
    const observer = new ResizeObserver(([entry]) => { height.current = entry.contentRect.height; });
    observer.observe(node);
    return () => { observer.disconnect(); height.current = 0; };
  }, [motion]);
  useLayoutEffect(() => {
    const node = viewport.current;
    if (!node?.animate || !height.current) return;
    // The desktop grid normally holds this height steady. A stacked layout needs
    // to move the controls below it as the graph replaces the route preview.
    const next = node.getBoundingClientRect().height;
    if (!next || Math.abs(next - height.current) < 1) return;
    const animation = node.animate([{ height: height.current + "px" }, { height: next + "px" }],
      { duration: motionTiming.content, easing: "cubic-bezier(.22,.8,.22,1)" });
    return () => animation.cancel();
  }, [live, motion]);

  return <div className="monitor-viewport" ref={viewport}>
    <AnimatePresence initial={false}>
      <MonitorView key={live ? "traffic" : "routes"}>{children}</MonitorView>
    </AnimatePresence>
  </div>;
}

function Elapsed({ since }: { since?: string }) {
  const active = usePageActive();
  const start = Date.parse(since ?? "");
  const [now, tick] = useState(Date.now);
  useEffect(() => {
    if (!active || !(start > 0)) return;
    tick(Date.now());
    const timer = window.setInterval(() => tick(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [active, start]);
  if (!(start > 0)) return <span>—</span>;
  const s = Math.max(0, Math.floor((now - start) / 1000));
  return <time dateTime={`PT${s}S`}>{[Math.floor(s / 3600), Math.floor(s / 60) % 60, s % 60].map(n => String(n).padStart(2, "0")).join(":")}</time>;
}

function rateSources(en: boolean, tunMode: boolean) {
  const text = (zh: string, english: string) => en ? english : zh;
  const option = (value: RateSource, label: string, scope: string, advice: string) => ({
    value, label,
    tooltip: <span className="rate-source-tip"><span>{scope}</span><span>{advice}</span></span>,
  });
  const sources = [option(
    "aggregate", text("聚合速率", "Aggregation"),
    text("只统计经 HypoMux 核心转发的流量。", "Counts only traffic forwarded by the HypoMux Core."),
    tunMode
      ? text("下载时持续为 0，先看「TUN」，再看「网卡实际速率」。",
        "If downloads stay at 0, check TUN first, then Adapters.")
      : text("下载时持续为 0，可切到「网卡实际速率」对照。",
        "If this stays at 0 during a download, check Adapters."),
  )];
  if (tunMode) sources.push(option(
    "tun", "TUN",
    text("统计 TUN 会话总流量，包括未走聚合的直连流量。",
      "Counts traffic through TUN, including direct connections that bypass the Core."),
    text("仍为 0 或显示「—」时，请查看「网卡实际速率」。",
      "If this stays at 0 or shows a dash, check Adapters."),
  ));
  sources.push(option(
    "nic", text("网卡实际速率", "Adapters"),
    text("统计所选网卡的全部流量，包括其他应用和局域网流量。",
      "Counts all traffic on the selected adapters, including other apps and local network traffic."),
    text("若仍为 0，请确认已选中下载所用的网卡。",
      "If this stays at 0, check that the adapter used for the download is selected."),
  ));
  return sources;
}

const bindingMessages = {
  ipv4: ["IPv4 地址已变，正在重连…", "Reconnecting after an IPv4 change…"],
  ipv6: ["IPv6 地址已变，正在重连…", "Reconnecting after an IPv6 change…"],
  dns: ["DNS 已变，正在重连…", "Reconnecting after a DNS change…"],
  selection: ["网卡已恢复，正在重新接入…", "Reconnecting a returning adapter…"],
  adapter: ["网卡已变，正在重连…", "Reconnecting after a link change…"],
  waiting: ["等待所选网卡恢复连接…", "Waiting for a selected link…"],
  retry: ["重连未完成，稍后自动重试", "Reconnection failed. Retrying soon…"],
} as const;

const stateNames = {
  waiting_network: ["等待网络", "Waiting for network"],
  stopped: ["未启动", "Stopped"], starting: ["正在连接", "Connecting"],
  running: ["运行中", "Running"], degraded: ["部分链路异常", "Degraded"],
  failed: ["连接失败", "Connection failed"], stopping: ["正在停止", "Stopping"],
};

export function EngineHero(props: Controls) {
  const { locale } = useI18n();
  const en = locale === "en";
  const { links, phase, telemetryUnavailable: stale, transitioning, startedAt, download, upload, history = [] } = props;
  const selectedCount = links.length;
  const [period, setPeriod] = useState(60);
  const [showHistory, setShowHistory] = useState(true);
  const panel = useId();
  const live = phase === "running" || phase === "degraded";
  const waiting = phase === "waiting_network";
  const starting = waiting || phase === "starting";
  const retry = phase === "failed" && props.cleanupPending;
  const recovery = starting && props.bindingRefresh && bindingMessages[props.bindingRefresh]?.[en ? 1 : 0];
  const action = waiting ? (en ? "Cancel wait" : "取消等待")
    : recovery ? (en ? "Cancel reconnection" : "取消重连") : starting ? (en ? "Cancel start" : "取消启动") : phase === "stopping" ? (en ? "Stopping" : "正在停止")
    : retry ? (en ? "Retry network cleanup" : "重试恢复网络设置")
    : live ? (en ? "Stop network service" : "停止网络服务") : (en ? "Start network service" : "启动网络服务");
  const disabled = phase === "stopping" || (!live && !starting && !retry && (!selectedCount || stale || transitioning));
  const ready = selectedCount ? (en ? `${selectedCount} link${selectedCount === 1 ? "" : "s"} ready` : `${selectedCount} 条链路就绪`)
    : (en ? "Enable a link to start" : "请启用至少一条链路");
  const state = retry ? (en ? "Recovery needed" : "网络待恢复") : stale ? (en ? "Status unknown" : "状态待确认") : recovery ? (en ? "Reconnecting" : "正在重连") : stateNames[phase][en ? 1 : 0];

  const busy = starting || phase === "stopping";
  const waitingForRate = download == null || upload == null;
  const chart = showHistory && live && !stale && !waitingForRate;
  const statusColor = stale || phase === "degraded" ? "warning" : phase === "failed" ? "danger"
    : busy ? "accent" : live ? "success" : "default";
  const buttonText = recovery && en ? "Cancel" : busy ? action : retry ? (en ? "Retry cleanup" : "重试恢复") : live ? (en ? "Stop" : "停止聚合") : (en ? "Start" : "启动聚合");
  const switchView = showHistory ? (en ? "Hide history" : "收起趋势") : (en ? "Traffic history" : "查看速率趋势");
  const metrics = (
    <div className="speed-readings" key={props.rateSource}>
      <Rate direction="down" rate={download ?? 0} unavailable={!!stale || waitingForRate} />
      <Rate direction="up" rate={upload ?? 0} unavailable={!!stale || waitingForRate} />
    </div>
  );
  return (
    <section className="control-deck" aria-label={en ? "Network service" : "网络服务控制"} data-phase={phase}>
      <header className="session-heading">
        <div className="session-identity">
          <h1>{en ? "Aggregation" : "网络聚合"}</h1>
          <div className="session-state" role="status">
            <Chip className="session-chip" key={state} size="sm" variant="soft" color={statusColor}>
              {busy ? <Spinner size="sm" /> : <i aria-hidden="true" />}{state}
            </Chip>
          </div>
          {phase === "stopped" && !stale && <QuickStart />}
          {live && !stale && startedAt && (
            <Hint content={en ? "Session duration" : "运行时长"}>
              <span className="session-elapsed">
                <Clock3 size={14} aria-hidden="true" /><Elapsed since={startedAt} />
              </span>
            </Hint>
          )}
        </div>
        {props.summary}
      </header>
      <Panel className="session-layout traffic-card" aria-label={en ? "Network overview" : "网络概览"}>
        <div className="session-monitor">
          <Monitor live={live || !!stale}>
          {live || stale ? (
            <Tabs className="traffic" selectedKey={String(period)} onSelectionChange={key => setPeriod(Number(key))}>
              <div className="session-overview">
                {metrics}
                {live && !stale && (
                  <div className="rate-controls">
                    <div className="rate-source">
                      <Segments<RateSource> label={en ? "Speed source" : "速率来源"}
                        value={props.rateSource} onChange={props.onRateSourceChange} items={rateSources(en, !!props.tunMode)} />
                    </div>
                    <div className="history-actions">
                      {showHistory && (
                        <Tabs.ListContainer className="history-range">
                          <Tabs.List aria-label={en ? "Time span" : "图表时间范围"}>
                            {[15, 30, 60].map(n => (
                              <Tabs.Tab key={n} id={String(n)}>
                                {n}{en ? "s" : " 秒"}<Tabs.Indicator />
                              </Tabs.Tab>
                            ))}
                          </Tabs.List>
                        </Tabs.ListContainer>
                      )}
                      <IconAction className="history-toggle" label={switchView} isIconOnly={showHistory}
                        aria-expanded={showHistory} aria-controls={panel} onPress={() => setShowHistory(shown => !shown)}>
                        {showHistory ? <Network size={16} /> : <><ChartSpline size={16} />{switchView}</>}
                      </IconAction>
                    </div>
                  </div>
                )}
              </div>
              <div id={panel} className="traffic-content">
                {chart && (
                  <Tabs.Panel className="plot-panel" id={String(period)}>
                    <TrafficGraph key={props.rateSource} seconds={period} samples={history} />
                  </Tabs.Panel>
                )}
                {!showHistory && !stale && <NetworkStack links={links} />}
                {(stale || (showHistory && waitingForRate)) && (
                  <p className="traffic-unavailable" role="status">
                    <ChartSpline size={22} aria-hidden="true" />
                    {stale ? (en ? "Waiting for live statistics" : "等待实时统计恢复")
                      : props.rateSource === "tun" ? (en ? "Waiting for TUN traffic data" : "等待 TUN 速率读数")
                      : (en ? "Waiting for readings from all selected adapters" : "等待所选网卡的完整读数")}
                  </p>
                )}
              </div>
            </Tabs>
          ) : (
            <div className="session-idle" data-ready={selectedCount > 0}>
              {retry ? <ShieldAlert className="recovery-symbol" size={32} aria-hidden="true" /> : <NetworkStack links={links} />}
              <h2 key={recovery || (busy || retry ? phase : ready)} aria-live="polite">
                {retry ? (en ? "Restore network settings before starting." : "请先恢复网络设置，再启动聚合") :
                  waiting ? (en ? "Aggregation will start when the selected links are ready." : "所选网卡就绪后将自动启动聚合。") :
                  recovery || (starting ? (en ? "Connecting selected links…" : "正在接入所选链路…") :
                  phase === "stopping" ? (en ? "Stopping aggregation…" : "正在停止聚合…") : ready)}
              </h2>
            </div>
          )}
          </Monitor>
        </div>
        <section className="session-controls" aria-label={en ? "Aggregation controls" : "聚合控制"}>
          {props.mode}
          {props.strategy}
          <Button className="power-control" variant={live ? "danger-soft" : "primary"}
            data-start={!live && !busy && !retry}
            aria-label={action} aria-busy={busy} isDisabled={disabled} onPress={props.onToggle}>
            <span key={phase} aria-hidden="true" className="power-glyph">
              {starting ? <X size={18} /> : phase === "stopping" ? <Spinner size="sm" /> : retry ? <RotateCcw size={18} /> : <Power size={18} />}
            </span>
            <span key={buttonText} className="power-label">{buttonText}</span>
          </Button>
        </section>
      </Panel>
    </section>
  );
}
