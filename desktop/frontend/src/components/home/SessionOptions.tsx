import { useId } from "react";
import { Dropdown, Option, Tooltip } from "@fluentui/react-components";
import { ArrowRouting20Regular, Options20Regular } from "@fluentui/react-icons";
import { useI18n } from "../../i18n/i18n";
import type { EngineMode, EnginePhase } from "../../state/useEngineState";
import { getSchedulingStrategy, schedulingStrategies } from "./schedulingStrategies";

type Options = {
  mode: EngineMode;
  phase: EnginePhase;
  transitioning: boolean;
  weighted: boolean;
  selectedStrategy?: string;
  onStrategyChange?: (value: string) => void;
  socksPort: number;
  httpPort: number;
  systemProxyTakeover: boolean;
  onModeChange: (mode: EngineMode) => void;
  onWeightedChange: (value: boolean) => void;
};

export function SessionOptions(props: Options) {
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

  return (
    <section className="session-actions" aria-labelledby="session-options">
      <h2 id="session-options">{en ? "Options" : "聚合选项"}</h2>
      <div className="selector-group">
        <Tooltip relationship="description" content={live ? (en ? "Stop aggregation to switch modes." : "停止聚合后可以切换模式。") : manual ? proxy : hint}>
          <div className="selector-item" tabIndex={live ? 0 : undefined}>
            <i><ArrowRouting20Regular /></i>
            <span>{en ? "Mode" : "接入模式"}</span>
            {manual && <small className="local-ports" title={hint}>HTTP {httpPort} · SOCKS5 {socksPort}</small>}
            <Dropdown className="quick-menu" aria-label={en ? "Aggregation mode" : "聚合模式"} aria-describedby={modeId}
              value={mode === "tun" ? tun : proxy} selectedOptions={[mode]} disabled={transitioning || live}
              onOptionSelect={(_, { optionValue }) => {
                if (optionValue === "tun" || optionValue === "proxy") props.onModeChange(optionValue);
              }}>
              <Option value="tun">{tun}</Option>
              <Option value="proxy">{proxy}</Option>
            </Dropdown>
          </div>
        </Tooltip>
        <Tooltip relationship="description" content={strategyHint}>
          <div className="selector-item is-strategy">
            <i><Options20Regular /></i>
            <span>{en ? "Strategy" : "调度策略"}</span>
            <Dropdown className="quick-menu" aria-label={en ? "Scheduling strategy" : "调度策略"} aria-describedby={strategyId}
              value={selected.label[en ? "en" : "zh"]} selectedOptions={[selected.id]} disabled={transitioning}
              onOptionSelect={(_, { optionValue }) => {
                const choice = schedulingStrategies.find(item => item.id === optionValue);
                if (!choice) return;
                if (props.onStrategyChange) props.onStrategyChange(choice.strategy);
                else props.onWeightedChange(choice.weighted);
              }}>
              {schedulingStrategies.map(choice => <Option key={choice.id} value={choice.id}>{choice.label[en ? "en" : "zh"]}</Option>)}
            </Dropdown>
          </div>
        </Tooltip>
      </div>
      <p id={modeId} className="visually-hidden">{hint}</p>
      <p id={strategyId} className="visually-hidden">{strategyHint}</p>
    </section>
  );
}
