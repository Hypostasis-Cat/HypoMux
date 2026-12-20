import { useEffect, useState } from "react";
import { Add16Regular, Checkmark16Regular, ChevronRight16Regular, Subtract16Regular, Warning16Regular } from "@fluentui/react-icons";
import type { AdapterFeedback, HomeAdapter } from "../../state/useEngineState";
import { useI18n } from "../../i18n/i18n";
import { NetworkHealthBadge } from "./NetworkHealthBadge";
import type { TrafficPoint } from "../../platform/contracts";
import { InterfaceGlyph } from "./InterfaceGlyph";
import { LinkHistory } from "./LinkHistory";
import { rateLabel } from "./timeline";

type LinkProps = {
  adapter: HomeAdapter;
  history?: TrafficPoint[];
  percentage: number;
  weighted: boolean;
  disabled: boolean;
  aggregating?: boolean;
  telemetryUnavailable?: boolean;
  expanded?: boolean;
  feedback?: AdapterFeedback["status"];
  feedbackToken?: AdapterFeedback;
  onOpenConnections: () => void;
  onSelectedChange: (checked: boolean) => void;
  onAllowedChange?: (checked: boolean) => void;
  onWeightChange: (value: number) => void;
};

function LinkWeight({ adapter, percentage, disabled, onWeightChange }: LinkProps) {
  const { locale, t } = useI18n();
  const [draft, setDraft] = useState(String(adapter.weight));
  const label = adapter.name + " " + t("home_bw_column");
  const locked = disabled || !adapter.selected;
  useEffect(() => setDraft(String(adapter.weight)), [adapter.weight]);
  const apply = (input: number) => {
    const value = Math.max(1, Math.min(100, Math.round(input)));
    setDraft(String(value));
    if (value !== adapter.weight) onWeightChange(value);
  };
  return (
    <div className="link-weight" onClick={e => e.stopPropagation()} title={t("home_bw_column_hint")}>
      <span>{t("home_bw_column")} · {percentage}%</span>
      <div>
        <button type="button" disabled={locked || adapter.weight <= 1} aria-label={(locale === "en" ? "Decrease " : "降低 ") + label}
          onClick={() => apply(adapter.weight - 1)}><Subtract16Regular /></button>
        <input inputMode="numeric" value={draft} aria-label={label} disabled={locked}
          onChange={event => {
            const value = event.target.value;
            if (!/^\d{0,3}$/.test(value)) return;
            setDraft(value);
            if (+value >= 1 && +value <= 100) onWeightChange(+value);
          }}
          onKeyDown={event => {
            if (event.key === "Enter") event.currentTarget.blur();
            if (event.key !== "ArrowUp" && event.key !== "ArrowDown") return;
            event.preventDefault();
            apply(adapter.weight + (event.key === "ArrowUp" ? 1 : -1));
          }}
          onBlur={() => apply(+draft || adapter.weight)} />
        <button type="button" disabled={locked || adapter.weight >= 100} aria-label={(locale === "en" ? "Increase " : "提高 ") + label}
          onClick={() => apply(adapter.weight + 1)}><Add16Regular /></button>
      </div>
    </div>
  );
}

function Device({ adapter, feedback, feedbackToken }: LinkProps) {
  const [confirmed, setConfirmed] = useState(false);
  useEffect(() => {
    setConfirmed(feedback === "success");
    if (feedback !== "success") return;
    const timer = window.setTimeout(() => setConfirmed(false), 1600);
    return () => window.clearTimeout(timer);
  }, [feedback, feedbackToken]);
  return (
    <span className="device-symbol" title={adapter.description}>
      <InterfaceGlyph adapter={adapter} />
      {feedback && (feedback !== "success" || confirmed) && <span className={`adapter-operation-icon is-${feedback}`} aria-hidden="true">
        {feedback === "pending" ? <i className="adapter-operation-ring" /> : feedback === "error" ? <Warning16Regular /> : <Checkmark16Regular />}
      </span>}
    </span>
  );
}

function LinkDetails({ adapter, disabled, onAllowedChange }: LinkProps) {
  const { locale } = useI18n();
  const en = locale === "en";
  const label = (state?: string) => {
    switch (state) {
      case "healthy": return en ? "Available" : "可用";
      case "unavailable": return en ? "No address" : "无地址";
      case "cooldown": return en ? "Cooling down" : "暂不可用";
      case "probing": return en ? "Probing" : "探测中";
      default: return en ? "Not checked" : "未检测";
    }
  };
  const measure = (v: number | undefined, unit: string) => v === undefined ? "—" : v.toLocaleString(locale, { maximumFractionDigits: 1 }) + unit;
  return (
    <div className="link-details" onClick={event => event.stopPropagation()}>
      <div className="link-inspector">
        <NetworkHealthBadge health={adapter.health} />
        {adapter.address && <span>IPv4 {label(adapter.ipv4Health)}</span>}
        {adapter.source_ipv6 && <span>IPv6 {label(adapter.ipv6Health)}</span>}
        <span>{en ? "Latency" : "延迟"} {measure(adapter.latencyMS, " ms")}</span>
        <span>{en ? "Jitter" : "抖动"} {measure(adapter.jitterMS, " ms")}</span>
        <span>{en ? "ICMP non-response" : "ICMP 未回应"} {measure(adapter.lossRate, "%")}</span>
      </div>
      <div className="link-inspector">
        <span className="device-driver" title={adapter.description}>{adapter.description}</span>
        {onAllowedChange && <label className="egress-permission"
          title={adapter.selected ? (en ? "Remove this link from the pool to revoke access." : "先移出聚合，再取消出口权限。") :
            (en ? "Allow routing rules and DNS to use this interface." : "允许分流规则和 DNS 单独使用这张网卡。")}>
          <input type="checkbox" checked={!!(adapter.selected || adapter.allowed)} disabled={disabled || adapter.selected}
            aria-label={en ? `Allow ${adapter.name} for routing and DNS` : `允许 ${adapter.name} 作为指定出口`}
            onChange={event => onAllowedChange(event.currentTarget.checked)} />
          {en ? "Routing & DNS" : "允许指定出口"}
        </label>}
      </div>
    </div>
  );
}

export function NetworkAdapterItem(props: LinkProps) {
  const { adapter, feedback, disabled, weighted, telemetryUnavailable, onOpenConnections, onSelectedChange, expanded } = props;
  const en = useI18n().locale === "en";
  const { name, selected, allowed, kind, address, source_ipv6: v6, health } = adapter;
  const hint = en ? `View active connections for ${name}` : `查看 ${name} 的活动连接`;
  const quiet = !telemetryUnavailable && !adapter.connections && !adapter.downloadBPS && !adapter.uploadBPS && !props.aggregating;
  const standby = selected ? (en ? "Ready" : "就绪") : allowed ? (en ? "Not pooled" : "未参与聚合") : (en ? "Off" : "已停用");
  const status = feedback === "error" ? (en ? "Could not apply changes" : "变更未能生效")
    : feedback === "pending" ? (en ? "Applying changes" : "正在应用")
    : (en ? "Changes saved" : "变更已保存");
  const ip = [address, v6 && "IPv6 " + v6].filter(Boolean).join(" · ");
  const issue = adapter.ipv4Health === "cooldown" || adapter.ipv6Health === "cooldown";
  return (
    <article className={`link-row${feedback ? " has-" + feedback : ""}${weighted ? " has-weight" : ""}`}
      data-kind={kind === "wifi" ? "wifi" : adapter.is_virtual ? "virtual" : "ethernet"}
      data-enabled={!!(selected || allowed)} aria-busy={feedback === "pending"}
      onClick={() => {
        if (!disabled && window.getSelection()?.isCollapsed !== false) onSelectedChange(!selected);
      }}>
      <Device {...props} />
      <div className="device-name">
        <strong title={name}>{name}</strong>
        <span title={[address, v6].filter(Boolean).join(" · ")}>{ip || "—"}</span>
        {allowed && !selected && <small>{en ? "Egress only" : "仅出口"}</small>}
        {feedback && <span role="status" className="visually-hidden">{name} · {status}</span>}
        {!expanded && !issue && ["failed", "unstable", "cooldown"].includes(health) && <NetworkHealthBadge health={health} />}
      </div>
      <button className={quiet ? "link-activity is-quiet" : "link-activity"} title={hint} aria-label={hint} type="button"
        onClick={e => { e.stopPropagation(); onOpenConnections(); }}>
        {quiet ? <>{standby}<ChevronRight16Regular /></> : <>
        <LinkHistory samples={props.history} id={adapter.id} name={adapter.name} hidden={!!telemetryUnavailable} />
        <span className="link-speed"><b aria-label={en ? "Download" : "下载"}>↓</b> {telemetryUnavailable ? "—" : rateLabel(adapter.downloadBPS)}</span>
        <span className="link-speed"><b aria-label={en ? "Upload" : "上传"}>↑</b> {telemetryUnavailable ? "—" : rateLabel(adapter.uploadBPS)}</span>
        <span className="link-count">{telemetryUnavailable ? "—" : adapter.connections}
          <span> {en ? (adapter.connections === 1 ? "connection" : "connections") : "个连接"}</span>
        </span>
        </>}
      </button>
      {weighted && <LinkWeight {...props} />}
      <label className="link-toggle" title={en ? "Include in aggregation" : "参与聚合"} onClick={e => e.stopPropagation()}>
        <input type="checkbox" checked={selected} disabled={disabled}
          aria-label={(selected ? (en ? "Disable " : "停用 ") : (en ? "Enable " : "启用 ")) + name}
          onChange={event => onSelectedChange(event.currentTarget.checked)} />
        <span aria-hidden="true" />
      </label>
      {(expanded || issue) && <LinkDetails {...props} />}
    </article>
  );
}
