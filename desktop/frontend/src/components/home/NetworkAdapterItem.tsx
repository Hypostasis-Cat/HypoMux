import { useEffect, useState } from "react";
import { Button, Input, Tooltip } from "@fluentui/react-components";
import {
  Add16Regular,
  Warning16Regular,
  ArrowDownload20Regular,
  ArrowUpload20Regular,
  Subtract16Regular,
} from "@fluentui/react-icons";
import type { AdapterFeedback, HomeAdapter } from "../../state/useEngineState";
import { Sparkline } from "./ThroughputDisplay";
import { NetworkHealthBadge } from "./NetworkHealthBadge";
import { useI18n } from "../../i18n/i18n";

const formatRate = (bytesPerSecond: number) => {
  if (bytesPerSecond >= 1024 * 1024) return `${(bytesPerSecond / (1024 * 1024)).toFixed(1)} MB/s`;
  if (bytesPerSecond >= 1024) return `${(bytesPerSecond / 1024).toFixed(0)} KB/s`;
  return `${Math.round(bytesPerSecond)} B/s`;
};

export function NetworkAdapterItem({
  adapter,
  percentage,
  weighted,
  disabled,
  aggregating = false,
  telemetryUnavailable = false,
  expanded = false,
  feedback,
  feedbackToken,
  onOpenConnections,
  onSelectedChange,
  onAllowedChange,
  onWeightChange,
}: {
  adapter: HomeAdapter;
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
}) {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const familyHealthLabel = (state?: string) => state === "cooldown" ? text("暂不可用", "Cooling down") : state === "probing" ? text("恢复探测", "Probing") : state === "unavailable" ? text("无地址", "No address") : state === "healthy" ? text("可用", "Available") : text("未检测", "Not checked");
  const [inputValue, setInputValue] = useState(String(adapter.weight));
  useEffect(() => setInputValue(String(adapter.weight)), [adapter.weight]);
  const [resultSignal, setResultSignal] = useState<{ status?: "success" | "error"; sequence: number }>({ sequence: 0 });
  useEffect(() => {
    setResultSignal((previous) => ({
      status: feedback === "success" || feedback === "error" ? feedback : undefined,
      sequence: previous.sequence + 1,
    }));
    if (feedback !== "success") return;
    const timeout = window.setTimeout(() => setResultSignal((previous) => ({ ...previous, status: undefined })), 1800);
    return () => window.clearTimeout(timeout);
  }, [feedback, feedbackToken]);
  const visualFeedback = feedback === "pending" ? "pending" : resultSignal.status;
  const feedbackLabel = feedback === "pending"
    ? text("正在应用网卡变更", "Applying adapter changes")
    : feedback === "error"
      ? text("网卡变更失败，请重试", "Adapter changes failed; retry")
      : text(aggregating ? "网卡变更已应用于新连接" : "网卡选择已保存", aggregating ? "Adapter changes applied to new connections" : "Adapter selection saved");
  const toggleSelection = () => {
    if (!disabled) onSelectedChange(!adapter.selected);
  };
  const commit = (next: number) => {
    const normalized = Math.max(1, Math.min(100, Math.round(next)));
    setInputValue(String(normalized));
    onWeightChange(normalized);
  };
  const wifi = adapter.kind === "wifi";
  const address = [adapter.address, adapter.source_ipv6 && `IPv6 ${adapter.source_ipv6}`].filter(Boolean);
  const linkLabel = text(`查看 ${adapter.name} 的活动连接`, `View active connections for ${adapter.name}`);
  const alert = ["failed", "cooldown", "unstable"].includes(adapter.health);
  const dedicated = !adapter.selected && adapter.allowed;
  const inactive = !adapter.selected && !adapter.allowed;
  const egressHint = adapter.selected
    ? text("参与聚合的网卡也可用作指定出口。先移出聚合，再取消出口权限。", "Pool members can be used for routing and DNS. Remove this link from the pool to revoke access.")
    : text("允许分流规则和 DNS 单独使用这张网卡。", "Allow routing rules and DNS to use this link independently.");
  return (
    <article className={`link-row${inactive ? " is-muted" : ""}${weighted ? " has-weight" : ""}${visualFeedback ? ` has-${visualFeedback}` : ""}`}
      data-kind={wifi ? "wifi" : adapter.is_virtual ? "virtual" : "ethernet"}
      aria-busy={feedback === "pending"}
      onClick={() => { if (window.getSelection()?.isCollapsed !== false) toggleSelection(); }}>
      {visualFeedback && <span key={resultSignal.sequence} className={`adapter-operation-glow is-${visualFeedback}`} aria-hidden="true" />}
      <span className="visually-hidden" role="status" aria-live="polite" aria-atomic="true">{feedback ? `${adapter.name}: ${feedbackLabel}` : ""}</span>
      <div className="link-main">
        <span className="link-icon" title={feedback ? feedbackLabel : adapter.description}>
          <svg className="adapter-device-icon" viewBox="0 0 32 32" aria-hidden="true">
            {wifi ? <>
              <path d="M2 11c7.7-7.7 20.3-7.7 28 0M6.5 15.7a13.4 13.4 0 0 1 19 0M11 20.4a7.1 7.1 0 0 1 10 0" />
              <circle cx="16" cy="25" r="2.3" fill="currentColor" stroke="none" />
            </> : <path d="M5 5h22a2 2 0 0 1 2 2v13h-5v4h-4v4h-8v-4H8v-4H3V7a2 2 0 0 1 2-2Zm4 1v6m4.7-6v6m4.6-6v6M23 6v6" />}
          </svg>
          {visualFeedback && (
            <span key={resultSignal.sequence} className={`adapter-operation-icon is-${visualFeedback}`} aria-hidden="true">
              {visualFeedback === "pending" ? <span className="adapter-operation-ring" />
                : visualFeedback === "error" ? <Warning16Regular />
                  : <svg viewBox="0 0 24 24" fill="none"><path d="m5 12 4 4 10-10" /></svg>}
            </span>
          )}
        </span>
        <span className="link-name">
          <strong title={adapter.name}>{adapter.name}{dedicated && <small className="dedicated-label">{text("仅出口", "Egress only")}</small>}</strong>
          <span title={[adapter.address, adapter.source_ipv6].filter(Boolean).join(" · ")}>{address.join(" · ") || "—"}</span>
        </span>
        {alert && !expanded && <NetworkHealthBadge health={adapter.health} />}
      </div>
      <button type="button" className="link-activity" aria-label={linkLabel} title={linkLabel}
        onClick={event => { event.stopPropagation(); onOpenConnections(); }}>
        <Sparkline samples={telemetryUnavailable ? [] : adapter.samples} />
        <span className="link-rates">
          <span><ArrowDownload20Regular aria-label={text("下载", "Down")} />{telemetryUnavailable ? "—" : formatRate(adapter.downloadBPS)}</span>
          <span><ArrowUpload20Regular aria-label={text("上传", "Up")} />{telemetryUnavailable ? "—" : formatRate(adapter.uploadBPS)}</span>
        </span>
        <span className="link-count">{telemetryUnavailable ? "—" : adapter.connections}
          <span>{text(" 个连接", adapter.connections === 1 ? " connection" : " connections")}</span>
        </span>
      </button>
      {weighted && <div className="adapter-weight" onClick={event => event.stopPropagation()}>
        <div>
          <span>{t("home_bw_column")}</span>
          <strong title={text("新连接占比", "Share of new connections")} aria-label={text(`新连接占比 ${percentage}%`, `${percentage}% of new connections`)}>{percentage}%</strong>
        </div>
        <Tooltip content={`${t("home_bw_column_hint")}${text("（可用 ↑↓ 键调整）", " (Use ↑↓ keys to adjust)")}`} relationship="description">
          <Input
            className="weight-stepper"
            appearance="outline"
            size="small"
            value={inputValue}
            inputMode="numeric"
            disabled={!adapter.selected || disabled}
            aria-label={`${adapter.name} ${t("home_bw_column")}`}
            contentBefore={(
              <Button
                appearance="subtle"
                size="small"
                icon={<Subtract16Regular />}
                aria-label={`${text("降低", "Decrease")} ${adapter.name} ${t("home_bw_column")}`}
                disabled={!adapter.selected || disabled || adapter.weight <= 1}
                onClick={() => commit(adapter.weight - 1)}
              />
            )}
            contentAfter={(
              <Button
                appearance="subtle"
                size="small"
                icon={<Add16Regular />}
                aria-label={`${text("提高", "Increase")} ${adapter.name} ${t("home_bw_column")}`}
                disabled={!adapter.selected || disabled || adapter.weight >= 100}
                onClick={() => commit(adapter.weight + 1)}
              />
            )}
            onWheel={(event) => event.currentTarget.querySelector("input")?.blur()}
            onChange={(_, data) => {
              if (!/^\d{0,3}$/.test(data.value)) return;
              setInputValue(data.value);
              const value = Number(data.value);
              if (value >= 1 && value <= 100) onWeightChange(value);
            }}
            onBlur={() => commit(Number(inputValue) || adapter.weight)}
            onKeyDown={(event) => {
              if (event.key === "ArrowUp") {
                event.preventDefault();
                commit(adapter.weight + 1);
              } else if (event.key === "ArrowDown") {
                event.preventDefault();
                commit(adapter.weight - 1);
              }
            }}
          />
        </Tooltip>
      </div>}
      <label className="link-toggle" title={text("参与聚合", "Include in aggregation")} onClick={event => event.stopPropagation()}>
        <input type="checkbox" checked={adapter.selected} disabled={disabled}
          onChange={event => onSelectedChange(event.currentTarget.checked)}
          aria-label={`${adapter.selected ? text("停用", "Disable") : text("启用", "Enable")} ${adapter.name}`} />
        <span aria-hidden="true" />
      </label>
      {(expanded || adapter.ipv4Health === "cooldown" || adapter.ipv6Health === "cooldown") &&
        <div className="link-details" onClick={event => event.stopPropagation()}>
          <NetworkHealthBadge health={adapter.health} />
          {adapter.address && <span>IPv4 {familyHealthLabel(adapter.ipv4Health)}</span>}
          {adapter.source_ipv6 && <span>IPv6 {familyHealthLabel(adapter.ipv6Health)}</span>}
          <span>{text("延迟", "Latency")} {adapter.latencyMS === undefined ? "—" : `${adapter.latencyMS.toLocaleString(locale, { maximumFractionDigits: 1 })} ms`}</span>
          <span>{text("ICMP 未回应", "ICMP non-response")} {adapter.lossRate === undefined ? "—" : `${adapter.lossRate.toLocaleString(locale, { maximumFractionDigits: 1 })}%`}</span>
          {expanded && onAllowedChange && (
            <Tooltip content={egressHint} relationship="description">
              <label className="egress-permission">
                <input type="checkbox" checked={Boolean(adapter.selected || adapter.allowed)}
                  disabled={disabled || adapter.selected}
                  aria-label={text(`允许 ${adapter.name} 作为指定出口`, `Allow ${adapter.name} for routing and DNS`)}
                  onChange={event => onAllowedChange(event.currentTarget.checked)} />
                {text("允许指定出口", "Routing & DNS")}
              </label>
            </Tooltip>
          )}
          <span title={adapter.description}>{adapter.description}</span>
        </div>}
    </article>
  );
}
