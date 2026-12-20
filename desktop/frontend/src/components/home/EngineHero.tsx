import { useEffect, useId, useState } from "react";
import { DataLine20Regular, Dismiss20Regular } from "@fluentui/react-icons";
import { useI18n } from "../../i18n/i18n";
import type { TrafficPoint } from "../../platform/contracts";
import type { EnginePhase } from "../../state/useEngineState";
import { Rate } from "./ThroughputDisplay";
import { TrafficGraph } from "./TrafficGraph";
import type { Interface } from "./InterfaceGlyph";
import { NetworkStack } from "./NetworkStack";

type Controls = {
  phase: EnginePhase;
  links: readonly Interface[];
  download: number;
  upload: number;
  startedAt?: string;
  history?: TrafficPoint[];
  transitioning: boolean;
  telemetryUnavailable?: boolean;
  onToggle: () => void;
};

function Elapsed({ since }: { since?: string }) {
  const start = Date.parse(since ?? "");
  const [now, tick] = useState(Date.now);
  useEffect(() => {
    if (!(start > 0)) return;
    const timer = window.setInterval(() => tick(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [start]);
  if (!(start > 0)) return <span>—</span>;
  const s = Math.max(0, Math.floor((now - start) / 1000));
  return <time dateTime={`PT${s}S`}>{[Math.floor(s / 3600), Math.floor(s / 60) % 60, s % 60].map(n => String(n).padStart(2, "0")).join(":")}</time>;
}

const stateNames = {
  stopped: ["聚合已关闭", "Aggregation off"], starting: ["正在连接", "Connecting"],
  running: ["聚合已开启", "Aggregation on"], degraded: ["部分链路异常", "Degraded"],
  failed: ["连接失败", "Connection failed"], stopping: ["正在停止", "Stopping"],
};

export function EngineHero(props: Controls) {
  const { t, locale } = useI18n();
  const en = locale === "en";
  const { links, phase, telemetryUnavailable: stale, transitioning, startedAt, download, upload, history = [] } = props;
  const selectedCount = links.length;
  const [period, setPeriod] = useState(60);
  const [showHistory, setShowHistory] = useState(false);
  const panel = useId();
  const live = phase === "running" || phase === "degraded";
  const starting = phase === "starting";
  const action = starting ? (en ? "Cancel start" : "取消启动") : phase === "stopping" ? (en ? "Stopping" : "正在停止")
    : live ? (en ? "Stop network service" : "停止网络服务") : (en ? "Start network service" : "启动网络服务");
  const disabled = phase === "stopping" || (!live && !starting && (!selectedCount || stale || transitioning));
  const ready = selectedCount ? (en ? `${selectedCount} link${selectedCount === 1 ? "" : "s"} ready` : `${selectedCount} 条链路就绪`)
    : (en ? "Enable a link to start" : "请启用至少一条链路");
  const state = stale ? (en ? "Status unknown" : "状态待确认") : stateNames[phase][en ? 1 : 0];

  return (
    <section className="control-deck" aria-label={t("home_engine_control")} data-phase={phase} data-live={live && !stale}>
      <div className="session-overview">
        <div className="session-switch">
          <h1 role="status" key={state} className="motion-inline-swap">{state}</h1>
          <button type="button" className="power-control" title={action} aria-pressed={live}
            aria-label={action} aria-busy={transitioning} data-pending={starting || phase === "stopping"}
            onClick={props.onToggle} disabled={disabled}><span /></button>
        </div>
        <div className="session-caption">
          {stale ? "—" : live ? <>
            <span>{en ? `${selectedCount} active link${selectedCount === 1 ? "" : "s"}` : `${selectedCount} 条链路参与聚合`}</span>
            <Elapsed since={startedAt} />
          </> : starting ? (en ? "Click again to cancel" : "再次点击可取消") : phase === "stopping" ? (en ? "Please wait" : "请稍候") : ready}
        </div>
        <div className="speed-readings">
          <Rate direction="down" rate={download} unavailable={!!stale} />
          <Rate direction="up" rate={upload} unavailable={!!stale} />
        </div>
        {live && !stale && <button className="history-toggle" aria-expanded={showHistory} aria-controls={panel}
          onClick={() => setShowHistory(!showHistory)}>
          {showHistory ? <Dismiss20Regular /> : <DataLine20Regular />}
          {showHistory ? (en ? "Hide history" : "收起趋势") : (en ? "Traffic history" : "查看速率趋势")}
        </button>}
      </div>
      <div className="session-art" id={panel}>
        {showHistory && live && !stale ? <div className="session-history">
          <div className="history-range" role="group" aria-label={en ? "Time span" : "图表时间范围"}>
            {[15, 30, 60].map(n => <button key={n} type="button" aria-pressed={period === n}
              onClick={() => setPeriod(n)}>{n}{en ? "s" : " 秒"}</button>)}
          </div>
          <TrafficGraph seconds={period} samples={history} />
        </div> : <NetworkStack links={links} />}
      </div>
    </section>
  );
}
