import { Button, Checkbox, Input, Tooltip } from "@heroui/react";
import { useEffect, useId, useState } from "react";
import { ArrowDown, ArrowUp, Activity, Check, ChevronDown, ChevronRight, Link2, Minus, Plus, TriangleAlert } from "lucide-react";
import { IconAction } from "../ui/IconAction";
import { Toggle } from "../ui/Toggle";
import type { AdapterFeedback, HomeAdapter } from "../../state/useEngineState";
import { useI18n } from "../../i18n/i18n";
import { NetworkHealthBadge } from "./NetworkHealthBadge";
import type { TrafficPoint } from "../../platform/contracts";
import { InterfaceGlyph, interfaceKind } from "./InterfaceGlyph";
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
  onToggleDetails?: () => void;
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
  const share = percentage > 0 && percentage < 0.1 ? "<0.1" : Math.round(percentage * 10) / 10;
  useEffect(() => setDraft(String(adapter.weight)), [adapter.weight]);
  const apply = (input: number) => {
    const value = Math.max(1, Math.min(100, Math.round(input)));
    setDraft(String(value));
    if (value !== adapter.weight) onWeightChange(value);
  };
  return (
    <div className="link-weight" onClick={e => e.stopPropagation()} title={t("home_bw_column_hint")}>
      <span>{t("home_bw_column")} · {share}%</span>
      <div>
        <Button isIconOnly size="sm" variant="ghost" isDisabled={locked || adapter.weight <= 1} aria-label={(locale === "en" ? "Decrease " : "降低 ") + label}
          onPress={() => apply(adapter.weight - 1)}><Minus size={14} /></Button>
        <Input inputMode="numeric" value={draft} aria-label={label} disabled={locked}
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
        <Button isIconOnly size="sm" variant="ghost" isDisabled={locked || adapter.weight >= 100} aria-label={(locale === "en" ? "Increase " : "提高 ") + label}
          onPress={() => apply(adapter.weight + 1)}><Plus size={14} /></Button>
      </div>
    </div>
  );
}

function Device({ adapter, feedback, feedbackToken, status }: LinkProps & { status: string }) {
  const [confirmed, setConfirmed] = useState(false);
  useEffect(() => {
    setConfirmed(feedback === "success");
    if (feedback !== "success") return;
    const timer = window.setTimeout(() => setConfirmed(false), 1600);
    return () => window.clearTimeout(timer);
  }, [feedback, feedbackToken]);
  return (
    <span className="device-symbol" title={feedback && (feedback !== "success" || confirmed) ? status : adapter.description}>
      <InterfaceGlyph adapter={adapter} />
      {feedback && (feedback !== "success" || confirmed) && <span className={`adapter-operation-icon is-${feedback}`} aria-hidden="true">
        {feedback === "pending" ? <i className="adapter-operation-ring" /> : feedback === "error" ? <TriangleAlert size={18} /> : <Check size={20} />}
      </span>}
    </span>
  );
}

function LinkDetails({ adapter, disabled, onAllowedChange, telemetryUnavailable, id }: LinkProps & { id: string }) {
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
    <div className="link-details" id={id} onClick={event => event.stopPropagation()}>
      <div className="link-inspector">
        <NetworkHealthBadge health={adapter.health} />
        <span>{en ? "Connections" : "连接数"} {telemetryUnavailable ? "—" : adapter.connections}</span>
        {adapter.address && <span>IPv4 {label(adapter.ipv4Health)}</span>}
        {adapter.source_ipv6 && <span>IPv6 {label(adapter.ipv6Health)}</span>}
        <span>{en ? "Latency" : "延迟"} {measure(adapter.latencyMS, " ms")}</span>
        <span>{en ? "Jitter" : "抖动"} {measure(adapter.jitterMS, " ms")}</span>
        <span>{en ? "ICMP non-response" : "ICMP 未回应"} {measure(adapter.lossRate, "%")}</span>
      </div>
      <div className="link-inspector">
        <span className="device-driver" title={adapter.description}>{adapter.description}</span>
        {onAllowedChange && <div className="egress-permission"
          title={adapter.selected ? (en ? "Remove this link from the pool to revoke access." : "先移出聚合，再取消出口权限。") :
            (en ? "Allow routing rules and DNS to use this interface." : "允许分流规则和 DNS 单独使用这张网卡。")}>
          <Checkbox isSelected={!!(adapter.selected || adapter.allowed)} isDisabled={disabled || adapter.selected}
            aria-label={en ? `Allow ${adapter.name} for routing and DNS` : `允许 ${adapter.name} 作为指定出口`}
            onChange={onAllowedChange}>
            <Checkbox.Content>
              <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
              {en ? "Routing & DNS" : "允许指定出口"}
            </Checkbox.Content>
          </Checkbox>
        </div>}
      </div>
    </div>
  );
}

export const hasLinkIssue = (adapter: HomeAdapter) =>
  adapter.ipv4Health === "cooldown" || adapter.ipv6Health === "cooldown";

export function NetworkAdapterItem(props: LinkProps) {
  const detailsId = useId();
  const { adapter, feedback, disabled, weighted, telemetryUnavailable, onOpenConnections, onSelectedChange, expanded } = props;
  const en = useI18n().locale === "en";
  const { name, selected, allowed, address, source_ipv6: v6, health } = adapter;
  const hint = en ? `View active connections for ${name}` : `查看 ${name} 的活动连接`;
  const quiet = !telemetryUnavailable && !adapter.connections && !adapter.downloadBPS && !adapter.uploadBPS && !props.aggregating;
  const inactive = !selected && !adapter.connections && !adapter.downloadBPS && !adapter.uploadBPS && !telemetryUnavailable;
  const standby = selected ? (en ? "Ready" : "就绪") : allowed ? (en ? "Egress only" : "仅出口") : (en ? "Off" : "已停用");
  // An excluded link can still carry traffic from an explicit routing rule.
  // Keep the role beside its name only when the metrics occupy the status slot.
  const showRole = !selected && allowed && !quiet && !inactive;
  const status = feedback === "error" ? (en ? "Could not apply changes" : "变更未能生效")
    : feedback === "pending" ? (en ? "Applying changes" : "正在应用")
    : (en ? "Changes saved" : "变更已保存");
  const ip = [address, v6 && "IPv6 " + v6].filter(Boolean).join(" · ");
  const showDetails = expanded ?? hasLinkIssue(adapter);
  const detailLabel = showDetails
    ? (en ? "Collapse details for " + name : "收起 " + name + " 详情")
    : (en ? "Show details for " + name : "展开 " + name + " 详情");
  return (
    <article className={`link-row network-adapter${feedback ? " has-" + feedback : ""}${weighted ? " has-weight" : ""}`}
      data-kind={interfaceKind(adapter)}
      data-selected={selected} data-egress-only={!selected && !!allowed} data-locked={disabled} aria-busy={feedback === "pending"}
      onClick={event => {
        if (disabled || (event.target instanceof Element && event.target.closest("[data-copyable]"))) return;
        const selection = window.getSelection();
        if (selection && !selection.isCollapsed && event.currentTarget.contains(selection.anchorNode)) return;
        onSelectedChange(!selected);
      }}>
      <Device {...props} status={status} />
      <div className="device-name">
        <div className="device-title">
          <strong title={name}>{name}</strong>
          {showRole && <small>{standby}</small>}
        </div>
        <div className="device-address">
          <span data-copyable={!!ip || undefined} title={[address, v6].filter(Boolean).join(" · ")}>{ip || "—"}</span>
          {!showDetails && (hasLinkIssue(adapter) || ["failed", "unstable", "cooldown"].includes(health)) && <NetworkHealthBadge health={hasLinkIssue(adapter) ? "cooldown" : health} />}
        </div>
        {feedback && <span role="status" className="visually-hidden">{name} · {status}</span>}
      </div>
      <Tooltip delay={600}>
        <Button variant="ghost" className={quiet ? "plain link-activity is-quiet" : "plain link-activity"} aria-label={hint}
          onPress={() => onOpenConnections()}>
          {quiet ? <>
            {!showDetails && adapter.description && <span className="link-model">{adapter.description}</span>}
            <span className="link-standby">{standby}</span><ChevronRight size={15} />
          </> : <>
            <LinkHistory samples={props.history} id={adapter.id} hidden={inactive || !!telemetryUnavailable} />
            {inactive ? <span className="link-off">{standby}</span> : <>
              <span className="link-speed is-down"><ArrowDown aria-label={en ? "Download" : "下载"} size={15} />
                {telemetryUnavailable ? "—" : rateLabel(adapter.downloadBPS)}
              </span>
              <span className="link-speed is-up"><ArrowUp aria-label={en ? "Upload" : "上传"} size={15} />
                {telemetryUnavailable ? "—" : rateLabel(adapter.uploadBPS)}
              </span>
            </>}
            <span className="link-count">
              {adapter.latencyMS != null ? <Activity size={15} /> : <Link2 size={15} />}
              {telemetryUnavailable ? "—" : adapter.latencyMS != null
                ? Math.round(adapter.latencyMS) + " ms"
                : adapter.connections + (en ? (adapter.connections === 1 ? " link" : " links") : " 连接")}
            </span>
          </>}
        </Button>
        <Tooltip.Content>{hint}</Tooltip.Content>
      </Tooltip>
      {weighted && <LinkWeight {...props} />}
      <div className="link-toggle" title={en ? "Include in aggregation" : "参与聚合"} onClick={e => e.stopPropagation()}>
        <Toggle checked={selected} disabled={disabled && feedback !== "pending"} readOnly={disabled && feedback === "pending"}
          label={(selected ? (en ? "Disable " : "停用 ") : (en ? "Enable " : "启用 ")) + name}
          onChange={onSelectedChange} />
      </div>
      {props.onToggleDetails && (
        <div className="link-details-toggle" onClick={event => event.stopPropagation()}>
          <IconAction label={detailLabel} aria-expanded={showDetails} aria-controls={showDetails ? detailsId : undefined}
            onPress={props.onToggleDetails}>
            <ChevronDown size={16} />
          </IconAction>
        </div>
      )}
      {showDetails && <LinkDetails {...props} id={detailsId} />}
    </article>
  );
}
