import { Hint } from "../ui/Hint";
import { memo, useId } from "react";
import { LockKeyhole, Network, SlidersHorizontal } from "lucide-react";
import { Choice } from "../ui/Choice";
import { useI18n } from "../../i18n/i18n";
import type { EngineMode, EnginePhase } from "../../state/useEngineState";
import { getSchedulingStrategy, schedulingStrategies } from "./schedulingStrategies";

type Options = {
  mode: EngineMode;
  phase: EnginePhase;
  transitioning: boolean;
  weighted: boolean;
  control: "mode" | "strategy";
  selectedStrategy?: string;
  onStrategyChange?: (value: string) => void;
  socksPort: number;
  httpPort: number;
  systemProxyTakeover: boolean;
  onModeChange: (mode: EngineMode) => void;
  onWeightedChange: (value: boolean) => void;
};

export const SessionOptions = memo(function SessionOptions(props: Options) {
  const { locale } = useI18n();
  const en = locale === "en";
  const { mode, phase, weighted, selectedStrategy, systemProxyTakeover, httpPort, socksPort, transitioning } = props;
  const live = phase === "running" || phase === "degraded";
  const modeId = useId(), strategyId = useId();
  const proxy = systemProxyTakeover ? (en ? "System proxy" : "系统代理") : (en ? "Local proxy" : "本地代理");
  const tun = en ? "Virtual NIC · TUN" : "虚拟网卡 TUN";
  const manual = mode === "proxy" && !systemProxyTakeover;
  const hint = mode === "tun"
    ? (en ? "Check routes and permissions before starting the virtual adapter." : "启动虚拟网卡前会检查路由和系统权限。")
    : (manual ? (en ? "Local proxy ports only; Windows system proxy is unchanged" : "仅开放本地端口，不修改 Windows 系统代理")
      : (en ? "Apps using the Windows system proxy" : "接管遵循 Windows 系统代理的应用流量"))
      + ` · HTTP ${httpPort} · SOCKS5 ${socksPort}`;
  const selected = getSchedulingStrategy(weighted, selectedStrategy);
  const strategyHint = selected.description[en ? "en" : "zh"] +
    (live && selected.strategy !== "latency-first" ? (en ? " Changes apply to new connections." : " 变更仅影响新连接。") : "");

  if (props.control === "strategy") {
    return <Hint content={strategyHint}>
      <div className="session-strategy">
        <Choice label={en ? "Scheduling strategy" : "调度策略"} caption={en ? "Scheduling strategy" : "调度策略"} descriptionId={strategyId} icon={<SlidersHorizontal size={15} />}
          value={selected.id} disabled={transitioning}
          items={schedulingStrategies.map(item => ({
            id: item.id, label: item.label[en ? "en" : "zh"], description: item.summary[en ? "en" : "zh"],
          }))}
          onChange={id => {
            const choice = schedulingStrategies.find(item => item.id === id);
            if (!choice) return;
            if (props.onStrategyChange) props.onStrategyChange(choice.strategy);
            else props.onWeightedChange(choice.weighted);
          }} />
        <p id={strategyId} className="visually-hidden">{strategyHint}</p>
      </div>
    </Hint>;
  }

  const lock = en ? "Stop aggregation to switch modes." : "停止聚合后可以切换模式。";
  return <Hint content={live ? lock + " " + hint : hint}>
    <div className="session-mode">
      <Choice label={en ? "Aggregation mode" : "聚合模式"} caption={en ? "Aggregation mode" : "聚合模式"}
        descriptionId={modeId} icon={live ? <LockKeyhole size={15} /> : <Network size={16} />}
        items={[{ id: "proxy", label: proxy }, { id: "tun", label: tun }]} value={mode} disabled={transitioning || live}
        onChange={value => {
          if (value === "tun" || value === "proxy") props.onModeChange(value);
        }} />
      {manual && <small className="local-ports">HTTP {httpPort} · SOCKS5 {socksPort}</small>}
      <p id={modeId} className="visually-hidden">{hint}{live ? " " + lock : ""}</p>
    </div>
  </Hint>;
});
