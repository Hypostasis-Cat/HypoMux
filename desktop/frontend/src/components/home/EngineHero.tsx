import { useEffect, useId, useState } from "react";
import { Dropdown, Option, Tooltip } from "@fluentui/react-components";
import { getSchedulingStrategy, schedulingStrategies } from "./schedulingStrategies";
import type { EngineMode, EnginePhase } from "../../state/useEngineState";
import { useI18n } from "../../i18n/i18n";
import { Rate } from "./ThroughputDisplay";
import { SignalField } from "./SignalField";

function SessionClock({ startedAt }: { startedAt?: string }) {
  const [now, setNow] = useState(Date.now);
  const start = Date.parse(startedAt ?? "");
  useEffect(() => {
    if (!Number.isFinite(start) || start <= 0) return;
    const tick = () => setNow(Date.now());
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [start]);
  const seconds = start > 0 ? Math.max(0, Math.floor((now - start) / 1000)) : 0;
  const parts = [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, seconds % 60];
  return <time dateTime={`PT${seconds}S`}>{parts.map(n => String(n).padStart(2, "0")).join(":")}</time>;
}

export function EngineHero({
  phase,
  mode,
  selectedCount,
  download,
  upload,
  startedAt,
  transitioning,
  weighted,
  selectedStrategy,
  onStrategyChange,
  socksPort,
  httpPort,
  systemProxyTakeover,
  telemetryUnavailable = false,
  onModeChange,
  onWeightedChange,
  onToggle,
}: {
  phase: EnginePhase;
  mode: EngineMode;
  selectedCount: number;
  download: number;
  upload: number;
  startedAt?: string;
  transitioning: boolean;
  weighted: boolean;
  selectedStrategy?: string;
  onStrategyChange?: (value: string) => void;
  socksPort: number;
  httpPort: number;
  systemProxyTakeover: boolean;
  telemetryUnavailable?: boolean;
  onModeChange: (mode: EngineMode) => void;
  onWeightedChange: (value: boolean) => void;
  onToggle: () => void;
}) {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const modeId = useId();
  const strategyHintId = useId();
  const strategy = getSchedulingStrategy(weighted, selectedStrategy);
  const language = locale === "en" ? "en" : "zh";
  const active = phase === "running" || phase === "degraded";
  const manual = mode === "proxy" && !systemProxyTakeover;
  const canStart = selectedCount > 0 && !telemetryUnavailable;
  const modeLabel = mode === "tun" ? text("虚拟网卡 TUN", "Virtual NIC · TUN")
    : manual ? text("本地代理", "Local proxy") : text("系统代理", "System proxy");
  const modeHint = mode === "tun"
    ? text("通过虚拟网卡接管流量。启动前会检查路由、WFP 和系统权限。", "Uses a virtual network adapter. Checks routes, WFP and permissions before starting.")
    : (manual
        ? text("仅开放本地代理端口，不修改 Windows 系统代理", "Local proxy ports only; Windows system proxy is unchanged")
        : text("接管遵循系统代理的应用流量", "For apps that follow the Windows system proxy"))
      + ` · HTTP ${httpPort} · SOCKS5 ${socksPort}`;
  const strategyHint = strategy.description[language] +
    (active && strategy.strategy !== "latency-first" ? text(" 变更仅影响新连接。", " Changes apply to new connections.") : "");
  const actionLabel = phase === "starting" ? text("取消启动", "Cancel start")
    : phase === "stopping" ? text("正在停止", "Stopping")
    : active ? text("停止网络服务", "Stop network service") : text("启动网络服务", "Start network service");
  const phaseLabel = {
    running: text("聚合中", "Connected"),
    degraded: text("部分链路异常", "Degraded"),
    starting: text("正在连接", "Connecting"),
    stopping: text("正在停止", "Stopping"),
    failed: text("未能连接", "Failed to connect"),
    stopped: text("未连接", "Disconnected"),
  }[phase];
  const idleHint = selectedCount === 0
    ? text("请启用至少一条链路", "Enable a link to start")
    : text(`${selectedCount} 条链路就绪`, `${selectedCount} link${selectedCount === 1 ? "" : "s"} ready`);
  return (
    <section className="control-deck" data-phase={phase} data-live={active && !telemetryUnavailable} aria-label={t("home_engine_control")}>
      <div className="signal-stage">
        <SignalField download={download} upload={upload} live={active && !telemetryUnavailable} />
        <Rate direction="down" rate={download} unavailable={telemetryUnavailable} />
        <button className="power-control" type="button" aria-pressed={active} aria-busy={transitioning}
          title={actionLabel} aria-label={actionLabel} disabled={phase === "stopping" || (phase !== "starting" && !active && !canStart)} onClick={onToggle}>
          <span className="power-glass" aria-hidden="true">
            <svg viewBox="0 0 64 64">
              <path d="M32 7v23M17.1 15a23 23 0 1 0 29.8 0" />
            </svg>
          </span>
        </button>
        <Rate direction="up" rate={upload} unavailable={telemetryUnavailable} />
      </div>
      <div className="connection-state">
        <strong role="status" key={phase} className="motion-inline-swap"><i />
          {telemetryUnavailable ? text("状态待确认", "Status unknown") : phaseLabel}
        </strong>
        {telemetryUnavailable ? <span>—</span> : active ? <SessionClock startedAt={startedAt} />
          : <span>{phase === "starting" ? text("再次点击可取消", "Click again to cancel") : transitioning ? text("请稍候", "Please wait") : idleHint}</span>}
      </div>
      <div className="quick-selectors">
        <Tooltip relationship="description" content={active ? text("请先停止聚合再切换模式。", "Stop aggregation before switching modes.") : manual ? modeLabel : modeHint}>
          <div className="quick-selector" tabIndex={active ? 0 : undefined}>
            <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 3h8v6H8zM2 16h7v5H2zm13 0h7v5h-7zM12 9v4m-6.5 3v-3h13v3" /></svg>
            <Dropdown aria-label={text("聚合模式", "Aggregation mode")} aria-describedby={modeId}
              className="quick-menu" listbox={{ className: "quick-menu-options" }} value={modeLabel} selectedOptions={[mode]}
              disabled={transitioning || active}
              onOptionSelect={(_, { optionValue }) => {
                if (optionValue === "proxy" || optionValue === "tun") onModeChange(optionValue);
              }}>
              <Option value="tun">{text("虚拟网卡 TUN", "Virtual NIC · TUN")}</Option>
              <Option value="proxy">{systemProxyTakeover ? text("系统代理", "System proxy") : text("本地代理", "Local proxy")}</Option>
            </Dropdown>
          </div>
        </Tooltip>
        <Tooltip content={strategyHint} relationship="description">
          <div className="quick-selector">
            <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 5h3m4 0h11m-18 7h11m4 0h3M3 19h5m4 0h9M6 5a2 2 0 1 0 4 0 2 2 0 1 0-4 0Zm8 7a2 2 0 1 0 4 0 2 2 0 1 0-4 0Zm-6 7a2 2 0 1 0 4 0 2 2 0 1 0-4 0Z" /></svg>
            <Dropdown className="quick-menu" listbox={{ className: "quick-menu-options" }}
              aria-label={text("调度策略", "Scheduling strategy")} aria-describedby={strategyHintId}
              value={strategy.label[language]} selectedOptions={[strategy.id]} disabled={transitioning}
              onOptionSelect={(_, data) => {
                const next = schedulingStrategies.find(item => item.id === data.optionValue);
                if (!next) return;
                if (onStrategyChange) onStrategyChange(next.strategy);
                else onWeightedChange(next.weighted);
              }}>
              {schedulingStrategies.map(item => <Option key={item.id} value={item.id}>{item.label[language]}</Option>)}
            </Dropdown>
          </div>
        </Tooltip>
      </div>
      <p id={modeId} className={manual ? "port-note" : "visually-hidden"}>{modeHint}</p>
      <p id={strategyHintId} className="visually-hidden">{strategyHint}</p>
    </section>
  );
}
