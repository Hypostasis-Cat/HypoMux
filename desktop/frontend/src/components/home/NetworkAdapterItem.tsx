import { Hint } from "../ui/Hint";
import { Button, Checkbox, Chip, Spinner, Tooltip } from "@heroui/react";
import { lazy, Suspense, useEffect, useId, useRef, useState } from "react";
import { AnimatePresence, m, useIsPresent } from "motion/react";
import { contentTween, motionTiming, useMotionMode } from "../../theme/motion";
import { ArrowDown, ArrowUp, Activity, Check, ChevronDown, ChevronRight, Copy, Link2, TriangleAlert } from "lucide-react";
import { IconAction } from "../ui/IconAction";
import { Toggle } from "../ui/Toggle";
import type { AdapterFeedback, HomeAdapter } from "../../state/useEngineState";
import { useI18n } from "../../i18n/i18n";
import { NetworkHealthBadge } from "./NetworkHealthBadge";
import { linkNotices } from "./linkHealth";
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

// Preserve exact hundredths instead of rounding both halves of a split up
// (e.g. 18.75% + 81.25%). Keep repeating fractions short and equal weights equal.
export function weightShare(percentage: number) {
  if (percentage > 0 && percentage < .1) return "<0.1";
  const hundredths = Math.round(percentage * 100);
  const exact = Math.abs(percentage * 100 - hundredths) < 1e-8;
  return String(exact ? hundredths / 100 : Math.round(percentage * 10) / 10);
}

const WeightField = lazy(() => import("./WeightField"));

function LinkWeight({ adapter, percentage, disabled, onWeightChange }: LinkProps) {
  const { t } = useI18n();
  const label = adapter.name + " " + t("home_bw_column");
  const locked = disabled || !adapter.selected;
  const share = weightShare(percentage);
  return (
    <Hint content={t("home_bw_column_hint")}>
      <div className="link-weight" onClick={event => event.stopPropagation()}
        onKeyDownCapture={event => {
          if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) event.stopPropagation();
        }}>
        <span>{t("home_bw_column")} · {share}%</span>
        <Suspense fallback={<span className="weight-placeholder" aria-busy="true">{adapter.weight}</span>}>
          <WeightField label={label} weight={adapter.weight} disabled={locked} onWeightChange={onWeightChange} />
        </Suspense>
      </div>
    </Hint>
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
    <Hint content={feedback && (feedback !== "success" || confirmed) ? status : adapter.description}>
      <span className="device-symbol">
        <InterfaceGlyph adapter={adapter} />
        {feedback && (feedback !== "success" || confirmed) && <span className={`adapter-operation-icon is-${feedback}`} aria-hidden="true">
          {feedback === "pending" ? <Spinner className="adapter-operation-ring" size="sm" color="current" /> : feedback === "error" ? <TriangleAlert size={18} /> : <Check size={20} />}
        </span>}
      </span>
    </Hint>
  );
}

function LinkAddress({ family, value }: { family: "IPv4" | "IPv6"; value: string }) {
  const en = useI18n().locale === "en";
  const address = useRef<HTMLElement>(null);
  const [result, setResult] = useState<"copied" | "manual" | null>(null);
  useEffect(() => {
    if (!result) return;
    const timer = window.setTimeout(() => setResult(null), result === "copied" ? 1800 : 4000);
    return () => window.clearTimeout(timer);
  }, [result]);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setResult("copied");
    } catch {
      if (!address.current) return;
      window.getSelection()?.selectAllChildren(address.current);
      setResult("manual");
    }
  };
  const label = en ? `Copy ${family} address` : `复制 ${family} 地址`;
  const copied = en ? `${family} address copied` : `已复制 ${family} 地址`;
  return (
    <div className="link-address">
      <span>{family}</span>
      <code ref={address} data-copyable>{value}</code>
      <IconAction label={result === "copied" ? copied : label} onPress={() => void copy()}>
        {result === "copied" ? <Check size={14} /> : <Copy size={14} />}
      </IconAction>
      <span role="status" className={result === "manual" ? "link-copy-hint" : "visually-hidden"}>
        {result === "copied" ? copied : result === "manual" && (en ? "Press Ctrl+C to copy" : "按 Ctrl+C 复制")}
      </span>
    </div>
  );
}

function LinkDetails({ adapter, disabled, onAllowedChange, telemetryUnavailable, id, notices }: LinkProps & { id: string; notices: ReturnType<typeof linkNotices> }) {
  const present = useIsPresent();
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
    <div className="link-details" id={id} inert={!present} onClick={event => event.stopPropagation()}>
      {(adapter.address || adapter.source_ipv6) && <div className="link-inspector link-addresses">
        {adapter.address && <LinkAddress key={adapter.address} family="IPv4" value={adapter.address} />}
        {adapter.source_ipv6 && <LinkAddress key={adapter.source_ipv6} family="IPv6" value={adapter.source_ipv6} />}
      </div>}
      <div className="link-inspector">
        {!telemetryUnavailable && !notices.length && <NetworkHealthBadge health={adapter.health} />}
        <span>{en ? "Connections" : "连接数"} {telemetryUnavailable ? "—" : adapter.connections}</span>
        {!telemetryUnavailable && adapter.address && !notices.some(n => n.family === "IPv4") && <span>IPv4 {label(adapter.ipv4Health)}</span>}
        {!telemetryUnavailable && adapter.source_ipv6 && !notices.some(n => n.family === "IPv6") && <span>IPv6 {label(adapter.ipv6Health)}</span>}
        <span>{en ? "Latency" : "延迟"} {measure(adapter.latencyMS, " ms")}</span>
        <span>{en ? "Jitter" : "抖动"} {measure(adapter.jitterMS, " ms")}</span>
        <span>{en ? "ICMP non-response" : "ICMP 未回应"} {measure(adapter.lossRate, "%")}</span>
      </div>
      {notices.map(n => <div key={n.family ?? "link"} className="link-inspector">
        <NetworkHealthBadge health={n.health} label={n.label} />
        {n.detail && <span>{n.detail}</span>}
      </div>)}
      <div className="link-inspector">
        <Hint content={adapter.description}><span className="device-driver">{adapter.description}</span></Hint>
        {onAllowedChange && <Hint content={adapter.selected ? (en ? "Remove this link from the pool to revoke access." : "先移出聚合，再取消出口权限。") :
            (en ? "Allow routing rules and DNS to use this interface." : "允许分流规则和 DNS 单独使用这张网卡。")}>
          <div className="egress-permission">
            <Checkbox isSelected={!!(adapter.selected || adapter.allowed)} isDisabled={disabled || adapter.selected}
              aria-label={en ? `Allow ${adapter.name} for routing and DNS` : `允许 ${adapter.name} 作为指定出口`}
              onChange={onAllowedChange}>
              <Checkbox.Content>
                <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                {en ? "Routing & DNS" : "允许指定出口"}
              </Checkbox.Content>
            </Checkbox>
          </div>
        </Hint>}
      </div>
    </div>
  );
}

export const hasLinkIssue = (adapter: HomeAdapter) =>
  adapter.ipv4Health === "cooldown" || adapter.ipv6Health === "cooldown";

export function NetworkAdapterItem(props: LinkProps) {
  const detailsId = useId();
  const animate = useMotionMode() === "standard";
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
  const ip = address || (v6 && "IPv6 " + v6);
  const showDetails = expanded ?? hasLinkIssue(adapter);
  const [, tick] = useState(0);
  const notices = telemetryUnavailable ? [] : linkNotices(adapter, en, Date.now());
  const countdown = notices.some(notice => notice.countdown);
  useEffect(() => {
    if (!countdown) return;
    const id = window.setInterval(() => tick(value => value + 1), 1000);
    return () => window.clearInterval(id);
  }, [countdown]);
  const primary = notices[0];
  const showWarning = !telemetryUnavailable && !showDetails && (primary || health === "failed" || health === "unstable");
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
          <Hint content={name}><strong>{name}</strong></Hint>
          {showRole && <Chip color="accent" variant="soft" size="sm">{standby}</Chip>}
        </div>
        <div className="device-address">
          <Hint content={[address, v6].filter(Boolean).join(" · ")}><span data-copyable={!!ip || undefined}>{ip || "—"}</span></Hint>
          {showWarning ? <NetworkHealthBadge health={primary?.health ?? health} label={primary?.shortLabel}
            hint={notices.map(n => [n.label, n.detail].filter(Boolean).join(" · ")).join("\n") || undefined} />
            : address && v6 && <Hint content={v6}><Chip className="device-ipv6" size="sm" variant="soft" onClick={event => event.stopPropagation()}>IPv6</Chip></Hint>}
        </div>
        {feedback && <span role="status" className="visually-hidden">{name} · {status}</span>}
      </div>
      <Tooltip delay={600}>
        <Button variant="ghost" className={quiet ? "plain link-activity is-quiet" : "plain link-activity"} aria-label={hint}
          onPress={() => onOpenConnections()}>
          {quiet ? <>
            {!showDetails && adapter.description && <span className="link-model">{adapter.description}</span>}
            <Chip className="link-standby" key={standby} color={selected ? "success" : allowed ? "accent" : "default"} size="sm" variant="soft">{standby}</Chip><ChevronRight size={15} />
          </> : <>
            <LinkHistory samples={props.history} id={adapter.id} hidden={inactive || !!telemetryUnavailable} />
            {inactive ? <Chip className="link-off" color={allowed ? "accent" : "default"} size="sm" variant="soft">{standby}</Chip> : <>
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
      <Hint content={en ? "Include in aggregation" : "参与聚合"}>
        <div className="link-toggle" onClick={e => e.stopPropagation()}>
          <Toggle checked={selected} disabled={disabled && feedback !== "pending"} readOnly={disabled && feedback === "pending"}
            label={(selected ? (en ? "Disable " : "停用 ") : (en ? "Enable " : "启用 ")) + name}
            onChange={onSelectedChange} />
        </div>
      </Hint>
      {props.onToggleDetails && (
        <div className="link-details-toggle" onClick={event => event.stopPropagation()}>
          <IconAction label={detailLabel} aria-expanded={showDetails} aria-controls={showDetails ? detailsId : undefined}
            onPress={props.onToggleDetails}>
            <ChevronDown size={16} />
          </IconAction>
        </div>
      )}
      {animate ? <AnimatePresence initial={false}>
        {showDetails && <m.div key="details" className="link-details-wrap"
          initial={{ height: 0, opacity: 0, y: -6 }}
          animate={{ height: "auto", opacity: 1, y: 0 }}
          exit={{ height: 0, opacity: 0, y: -4, transition: { duration: motionTiming.detailsExit / 1000, ease: "easeInOut" } }}
          transition={contentTween}
          onClick={event => event.stopPropagation()}>
          <LinkDetails {...props} id={detailsId} notices={notices} />
        </m.div>}
      </AnimatePresence> : showDetails && <LinkDetails {...props} id={detailsId} notices={notices} />}
    </article>
  );
}
