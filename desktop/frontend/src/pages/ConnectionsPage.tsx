import { Hint } from "../components/ui/Hint";
import "./connections.css";
import "../theme/search-menu.css";
import { Panel, DialogBackdrop } from "../components/ui/Surfaces";
import { Button, Chip, Dropdown, Modal, SearchField, Spinner, ToggleButton, Tooltip } from "@heroui/react";
import { Toggle } from "../components/ui/Toggle";
import { IconAction } from "../components/ui/IconAction";
import { Notice } from "../components/ui/Notice";
import { Choice } from "../components/ui/Choice";
import { AppWindow, ArrowDown, ArrowUp, ArrowUpDown, ChevronRight, Cloud, Ellipsis, Gamepad2, Globe, ListFilter, ListTree, MessagesSquare, Plug, Plus, RefreshCw, Terminal, X } from "lucide-react";
import { createContext, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { VirtualRows, type VirtualRow } from "../components/VirtualRows";
import { EgressIcon } from "../components/EgressIcon";
import { useListShortcuts } from "../components/shell/useListShortcuts";
import { usePageActive } from "../components/shell/PageActivity";
import { PageHeader } from "../components/shell/PageHeader";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { ServiceAlert } from "../components/notifications/ServiceAlert";
import { useI18n } from "../i18n/i18n";
import { createClockFormatter } from "../i18n/clock";
import {
  appServices,
  type ConnectionListSnapshot,
  type ConnectionView,
  type RoutingBatchPreview,
  type RoutingRule,
  type RoutingDraft,
  type RoutingSnapshot,
  withServiceTimeout,
} from "../platform/services";
import { startSerialPoll } from "../platform/serialPoll";
import { isDesktopRuntime } from "../platform/runtime";
import type { createAdapterRuntime } from "../state/adapterRuntime";
import { localOutbounds } from "../state/multipath";
import { groupConnectionsByProcess, summarizeProcessRoutes } from "./connectionGroups";
import { ConnectionDuration, createDurationClock } from "./ConnectionDuration";
import {
  selectConnections,
  type ConnectionOutboundFilter,
} from "./connectionView";
import {
  type ConnectionSort,
  type ConnectionSortKey,
} from "./connectionSort";
import { routingRuleIdentity } from "./routingBatch";
import { routingFeedback } from "./routingEffect";
import { proxyRouteLabel } from "./routing/proxies";

type QuickRuleMatchType = "process" | "domain" | "ip";

type QuickRuleCandidate = {
  matchType: QuickRuleMatchType;
  value: string;
};

type ConnectionContextMenu = {
  connection: ConnectionView;
  x: number;
  y: number;
};

type QuickRuleSelection = QuickRuleCandidate & {
  connection: ConnectionView;
};

export const connectionRuleCandidates = (connection: ConnectionView): QuickRuleCandidate[] => {
  const candidates: QuickRuleCandidate[] = [
    { matchType: "process", value: connection.process?.trim() ?? "" },
    { matchType: "domain", value: connection.domain?.trim() ?? "" },
    { matchType: "ip", value: connection.remote_ip?.trim() ?? "" },
  ];
  return candidates.filter((candidate) => candidate.value.length > 0);
};

export const preferredConnectionRuleOutbound = (
  connection: ConnectionView,
  outbounds: RoutingDraft["outbounds"],
) => {
  const available = localOutbounds(outbounds);
  if (available.some((outbound) => outbound.id === connection.outbound)) return connection.outbound;
  if (connection.outbound === "adapter") {
    const adapterNames = [connection.outbound_detail, connection.adapter]
      .map((value) => value?.trim().toLocaleLowerCase())
      .filter(Boolean);
    const adapterOutbound = available.find((outbound) => {
      const label = outbound.label.trim().toLocaleLowerCase();
      const id = outbound.id.replace(/^nic_/, "").trim().toLocaleLowerCase();
      return adapterNames.includes(label) || adapterNames.includes(id);
    });
    if (adapterOutbound) return adapterOutbound.id;
  }
  return available.some((outbound) => outbound.id === "aggregation")
    ? "aggregation"
    : available[0]?.id ?? "";
};

const emptySnapshot: ConnectionListSnapshot = {
  phase: "stopped",
  mode: "tun",
  sampled_at: "",
  connections: [],
};

const formatBytes = (value: number) => {
  if (value >= 1024 * 1024 * 1024) return `${(value / (1024 * 1024 * 1024)).toFixed(1)} GB`;
  if (value >= 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1)} MB`;
  if (value >= 1024) return `${(value / 1024).toFixed(1)} KB`;
  return `${Math.max(0, value)} B`;
};

// Render bundled symbols without requesting any executable or file-system resource.
function ProcessMark({ name }: { name?: string }) {
  const stem = name?.trim().replace(/\.exe$/i, "").toLowerCase() ?? "";
  const Icon = /^(msedge|chrome|firefox|brave|opera|vivaldi)$/.test(stem) ? Globe
    : /^(cs2|steam|steamwebhelper|epicgameslauncher|xbox)$/.test(stem) ? Gamepad2
    : /^(discord|slack|telegram|wechat|weixin|teams|ms-teams)$/.test(stem) ? MessagesSquare
    : /^(onedrive|dropbox|googledrivefs)$/.test(stem) ? Cloud
    : /^(powershell|cmd|pwsh|windowsterminal|ssh)$/.test(stem) ? Terminal : AppWindow;
  return <span className="connection-process-icon" aria-hidden="true"><Icon size={18} /></span>;
}

const pauseSubscription = () => () => {};
const noAdapters = () => undefined;
type AdapterRuntime = Pick<ReturnType<typeof createAdapterRuntime>, "subscribe" | "getSnapshot">;
type Translate = (zh: string, en: string) => string;
const OpenMenuId = createContext<ConnectionView["id"] | undefined>(undefined);

// Only the visible adapter heading needs Home telemetry. Keep its subscription
// out of the rest of the list, which has its own snapshot cadence.
function AdapterSpeed({ name, runtime, text }: { name: string; runtime?: AdapterRuntime; text: Translate }) {
  const rates = usePageActive() ? runtime : undefined;
  const adapters = useSyncExternalStore(rates?.subscribe ?? pauseSubscription, rates?.getSnapshot ?? noAdapters);
  // Match the previous name-indexed map's last entry for duplicate names.
  let speed;
  for (const adapter of adapters ?? []) {
    if (adapter.name === name) speed = adapter;
  }
  return (
    <span className="connection-adapter-speed">
      <span><ArrowDown size={17} aria-label={text("下载", "Downloaded")} /> {formatBytes(Math.round(speed?.downloadBPS ?? 0))}/s</span>
      <span><ArrowUp size={17} aria-label={text("上传", "Uploaded")} /> {formatBytes(Math.round(speed?.uploadBPS ?? 0))}/s</span>
    </span>
  );
}

export function ConnectionsPage({
  onShowHome,
  initialAdapter = "",
  adapterRevision = 0,
  adapterRuntime,
}: {
  onShowHome?: () => void;
  initialAdapter?: string;
  adapterRevision?: number;
  adapterRuntime?: AdapterRuntime;
}) {
  const pageActive = usePageActive();
  const durationClock = useMemo(createDurationClock, []);
  const { locale } = useI18n();
  const formatClock = useMemo(() => createClockFormatter(locale), [locale]);
  const text = useCallback((zh: string, en: string) => locale === "en" ? en : zh, [locale]);
  const [snapshot, setSnapshot] = useState<ConnectionListSnapshot>(emptySnapshot);
  const [hasSnapshot, setHasSnapshot] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [live, setLive] = useState(true);
  const [query, setQuery] = useState("");
  const [groupProcesses, setGroupProcesses] = useState(true);
  const [expandedProcesses, setExpandedProcesses] = useState<Set<string>>(() => new Set());
  const [outboundFilter, setOutboundFilter] = useState<ConnectionOutboundFilter>("all");
  const [adapterFilter, setAdapterFilter] = useState(initialAdapter.trim());
  const [sort, setSort] = useState<ConnectionSort>({ key: "duration", direction: "descending" });
  const [contextMenu, setContextMenu] = useState<ConnectionContextMenu | null>(null);
  const [quickRule, setQuickRule] = useState<QuickRuleSelection | null>(null);
  // Retain the content during the modal exit animation to avoid a collapsing dialog.
  const [quickRuleOpen, setQuickRuleOpen] = useState(false);
  const [quickRuleSnapshot, setQuickRuleSnapshot] = useState<Pick<RoutingSnapshot, "rules" | "outbounds" | "proxies">>({
    rules: [],
    outbounds: [],
  });
  const [quickRuleOutbound, setQuickRuleOutbound] = useState("");
  const [quickRulePreview, setQuickRulePreview] = useState<RoutingBatchPreview | null>(null);
  const [quickRuleLoading, setQuickRuleLoading] = useState(false);
  const [quickRuleSaving, setQuickRuleSaving] = useState(false);
  const [quickRuleError, setQuickRuleError] = useState("");
  const searchRef = useRef<HTMLInputElement>(null);
  useListShortcuts(pageActive, searchRef);
  const requestActive = useRef(false);
  const connectionListRef = useRef<HTMLDivElement>(null);
  const contextMenuTargetRef = useRef<HTMLSpanElement>(null);
  const contextMenuOriginRef = useRef<HTMLElement | null>(null);

  const sortStatusId = useId();
  const quickRuleRequest = useRef(0);
  const pendingScrollTop = useRef<number | null>(null);
  const { notify } = useAppNotifications();
  const groupedByAdapter = adapterFilter.length > 0;
  const preview = import.meta.env.DEV && !isDesktopRuntime()
    && new URLSearchParams(window.location.search).get("fixture") === "connections";

  useEffect(() => {
    setAdapterFilter(initialAdapter.trim());
    setQuery("");
    setOutboundFilter("all");
  }, [adapterRevision, initialAdapter]);

  const textRef = useRef(text);
  textRef.current = text;

  const load = useCallback(async (manual = false) => {
    if (requestActive.current) return;
    requestActive.current = true;
    if (manual) setRefreshing(true);
    try {
      const next = preview
        ? (await import("./connectionPreview")).createConnectionPreview()
        : await withServiceTimeout(
        appServices.engine.connections(),
        8_000,
        textRef.current("读取活动连接", "Loading active connections"),
      );
      pendingScrollTop.current = connectionListRef.current?.scrollTop ?? null;
      setSnapshot({ ...next, connections: next.connections ?? [] });
      setHasSnapshot(true);
      setLoadError("");
    } catch (error) {
      // The poll runs every 1.5 s. A single alert follows the last successful sample.
      setLoadError((error instanceof Error ? error.message : String(error)) || textRef.current("读取失败", "Read failed"));
    } finally {
      requestActive.current = false;
      setLoading(false);
      setRefreshing(false);
    }
  }, [preview]);

  useEffect(() => {
    if (pageActive) void load();
  }, [load, pageActive]);

  useEffect(() => {
    if (!live || !pageActive) return;
    return startSerialPoll(() => document.hidden ? Promise.resolve() : load(), 1500);
  }, [live, load, pageActive]);

  useLayoutEffect(() => {
    const list = connectionListRef.current;
    const savedScrollTop = pendingScrollTop.current;
    if (!list || savedScrollTop === null) return;
    list.scrollTop = Math.min(savedScrollTop, Math.max(0, list.scrollHeight - list.clientHeight));
    pendingScrollTop.current = null;
  }, [snapshot]);

  // Keep the scroll position during live refreshes. A deliberate change to
  // the result set should start at the top of the newly ordered list.
  useLayoutEffect(() => {
    if (connectionListRef.current) connectionListRef.current.scrollTop = 0;
    pendingScrollTop.current = null;
  }, [adapterFilter, groupProcesses, outboundFilter, query, sort]);

  const filtered = useMemo(
    () => selectConnections(snapshot.connections, query, outboundFilter, adapterFilter, sort),
    [adapterFilter, outboundFilter, query, snapshot.connections, sort],
  );

  const totals = useMemo(() => {
    let up = 0, down = 0;
    for (const connection of snapshot.connections) {
      up += connection.bytes_up;
      down += connection.bytes_down;
    }
    return { up, down };
  }, [snapshot.connections]);

  const hasSingleAdapterRouting = useMemo(
    () => snapshot.connections.some((connection) => connection.outbound === "adapter"),
    [snapshot.connections],
  );

  useEffect(() => {
    if (!loading && outboundFilter === "adapter" && !hasSingleAdapterRouting) {
      setOutboundFilter("all");
    }
  }, [hasSingleAdapterRouting, loading, outboundFilter]);

  const processGroups = useMemo(
    () => groupProcesses ? groupConnectionsByProcess(filtered, sort) : [],
    [filtered, groupProcesses, sort],
  );
  const toggleProcess = useCallback((key: string) => setExpandedProcesses((previous) => {
    const next = new Set(previous);
    if (next.has(key)) next.delete(key);
    else next.add(key);
    return next;
  }), []);

  const policyName = useCallback((connection: ConnectionView) => {
    if (connection.proxy_name) {
      const base = connection.outbound === "direct" ? text("系统默认网卡", "System interface")
        : connection.outbound === "adapter" ? connection.outbound_detail || connection.adapter || "—"
        : text("多网卡聚合", "Aggregated");
      return `${base} → ${connection.proxy_name}`;
    }
    if (connection.outbound === "direct") {
      return text("直连", "Direct");
    }
    if (connection.outbound === "adapter") {
      return text(`单网卡分流 · ${connection.outbound_detail || connection.adapter || "—"}`, `Single-NIC route · ${connection.outbound_detail || connection.adapter || "—"}`);
    }
    return text("多网卡聚合", "Aggregated");
  }, [text]);

  const matchTypeLabel = useCallback((matchType: QuickRuleMatchType) => ({
    process: text("进程", "Process"),
    domain: text("域名", "Domain"),
    ip: "IP",
  })[matchType], [text]);

  const outboundLabel = useCallback((id: string, draft = quickRuleSnapshot) =>
    proxyRouteLabel(id, draft.proxies, base => {
      if (base === "aggregation") return text("多网卡聚合", "Aggregation");
      if (base === "direct") return text("直连", "Direct");
      if (base === "reject") return text("拒绝连接", "Reject connection");
      return draft.outbounds?.find(outbound => outbound.id === base)?.label ?? base.replace(/^nic_/, "");
    }, text), [quickRuleSnapshot, text]);

  const loadQuickRulePreview = useCallback(async (
    selection: QuickRuleSelection,
    outbound: string,
    rules: RoutingRule[],
    request: number,
  ) => {
    try {
      const preview = await appServices.routing.previewBatch(
        selection.matchType,
        [selection.value],
        outbound,
        rules,
      );
      if (quickRuleRequest.current === request) {
        setQuickRulePreview({ ...preview, items: preview.items ?? [] });
      }
    } catch (error) {
      if (quickRuleRequest.current !== request) return;
      setQuickRulePreview(null);
      setQuickRuleError(text("无法检查分流规则：", "Unable to check routing rule: ") + (error instanceof Error ? error.message : String(error)));
    }
  }, [text]);

  const openQuickRule = useCallback(async (candidate: QuickRuleCandidate, connection: ConnectionView) => {
    const selection = { ...candidate, connection };
    const request = quickRuleRequest.current + 1;
    quickRuleRequest.current = request;
    setContextMenu(null);
    setQuickRuleError("");
    setQuickRule(selection);
    setQuickRuleOpen(true);
    setQuickRuleLoading(true);
    setQuickRulePreview(null);
    try {
      const routingSnapshot = await appServices.routing.snapshot();
      if (quickRuleRequest.current !== request) return;
      const normalizedSnapshot = {
        ...routingSnapshot,
        rules: routingSnapshot.rules ?? [],
      };
      const outbound = preferredConnectionRuleOutbound(connection, normalizedSnapshot.outbounds);
      setQuickRuleSnapshot(normalizedSnapshot);
      setQuickRuleOutbound(outbound);
      if (outbound) {
        await loadQuickRulePreview(selection, outbound, normalizedSnapshot.rules, request);
      }
    } catch (error) {
      if (quickRuleRequest.current !== request) return;
      notify({
        title: text("无法读取分流规则", "Unable to load routing rules"),
        message: error instanceof Error ? error.message : String(error),
        intent: "error",
        dedupeKey: "connections:quick-rule-load",
      });
      setQuickRuleOpen(false);
    } finally {
      if (quickRuleRequest.current === request) setQuickRuleLoading(false);
    }
  }, [loadQuickRulePreview, notify, text]);

  const changeQuickRuleOutbound = useCallback((outbound: string) => {
    if (!quickRule) return;
    const request = quickRuleRequest.current + 1;
    quickRuleRequest.current = request;
    setQuickRuleOutbound(outbound);
    setQuickRuleError("");
    setQuickRulePreview(null);
    setQuickRuleLoading(true);
    void loadQuickRulePreview(
      quickRule,
      outbound,
      quickRuleSnapshot.rules ?? [],
      request,
    ).finally(() => {
      if (quickRuleRequest.current === request) setQuickRuleLoading(false);
    });
  }, [loadQuickRulePreview, quickRule, quickRuleSnapshot.rules]);

  const saveQuickRule = useCallback(async () => {
    if (!quickRule || !quickRuleOutbound || !quickRulePreview || quickRuleSaving) return;
    setQuickRuleError("");
    setQuickRuleSaving(true);
    try {
      // Preserve the order and revision across a concurrent editor's save.
      const latest = await appServices.routing.snapshot();
      if (!latest.revision?.trim()) {
        throw new Error(text("未能读取最新的规则版本，请重新打开分流设置。", "Unable to read the rule version. Reopen routing settings."));
      }
      const latestRules = latest.rules ?? [];
      const preview = await appServices.routing.previewBatch(
        quickRule.matchType,
        [quickRule.value],
        quickRuleOutbound,
        latestRules,
      );
      const item = preview.items?.[0];
      if (!item || item.status === "invalid") {
        setQuickRulePreview({ ...preview, items: preview.items ?? [] });
        throw new Error(item?.message || text("规则内容无效", "The rule value is invalid"));
      }
      if (item.status === "duplicate") {
        setQuickRuleOpen(false);
        notify({
          title: text("规则已经存在", "Rule already exists"),
          message: text("没有修改现有规则。", "Existing rules were left unchanged."),
          intent: "info",
          dedupeKey: "connections:quick-rule-duplicate",
        });
        return;
      }
      const confirmedItem = quickRulePreview?.items?.[0];
      if (item.status === "conflict" && (confirmedItem?.status !== "conflict"
        || confirmedItem.existing_outbound !== item.existing_outbound)) {
        setQuickRuleSnapshot(latest);
        setQuickRulePreview(preview);
        notify({
          title: text("现有规则已变化", "Existing rule changed"),
          message: text("请查看最新冲突后再次确认更新。", "Review the latest conflict before confirming the update."),
          intent: "warning",
          dedupeKey: "connections:quick-rule-changed",
        });
        return;
      }
      const identity = routingRuleIdentity(item.rule.match_type, item.rule.value);
      const nextRules = item.status === "conflict"
        ? latestRules.filter((rule) => routingRuleIdentity(rule.match_type, rule.value) !== identity)
        : [...latestRules];
      nextRules.push(item.rule);
      const saved = await appServices.routing.save(nextRules, latest.match_order ?? undefined, latest.revision);
      const feedback = routingFeedback(saved, snapshot.phase, snapshot.mode, text);
      setQuickRuleOpen(false);
      const savedRule = `${matchTypeLabel(quickRule.matchType)} ${item.rule.value} → ${outboundLabel(quickRuleOutbound, latest)}`;
      notify({
        title: item.status === "conflict"
          ? text("分流规则已更新", "Routing rule updated")
          : text("分流规则已添加", "Routing rule added"),
        message: `${savedRule} · ${feedback.message}`,
        intent: feedback.intent,
        dedupeKey: `connections:quick-rule-saved:${identity}`,
      });
    } catch (error) {
      setQuickRuleError(error instanceof Error ? error.message : String(error));
      notify({
        title: text("无法保存分流规则", "Unable to save routing rule"),
        message: error instanceof Error ? error.message : String(error),
        intent: "error",
        dedupeKey: "connections:quick-rule-save",
      });
    } finally {
      setQuickRuleSaving(false);
    }
  }, [matchTypeLabel, notify, outboundLabel, quickRule, quickRuleOutbound, quickRulePreview, quickRuleSaving, snapshot.mode, snapshot.phase, text]);

  const engineRunning = snapshot.phase === "running";
  const hasViewFilter = query.trim().length > 0 || outboundFilter !== "all" || groupedByAdapter;
  function clearFilters() {
    setQuery("");
    setOutboundFilter("all");
    setAdapterFilter("");
    searchRef.current?.focus();
  }
  const columns: Array<{
    key: ConnectionSortKey;
    label: string;
    shortLabel?: string;
    defaultDirection: ConnectionSort["direction"];
  }> = [
    { key: "process", label: text("进程", "Process"), defaultDirection: "ascending" },
    { key: "destination", label: text("目标", "Destination"), shortLabel: text("目标", "Target"), defaultDirection: "ascending" },
    { key: "policy", label: text("出口策略", "Egress policy"), shortLabel: text("出口", "Egress"), defaultDirection: "ascending" },
    { key: "traffic", label: text("流量", "Traffic"), defaultDirection: "descending" },
    { key: "duration", label: text("时长", "Duration"), defaultDirection: "descending" },
  ];
  const activeSortColumn = columns.find((column) => column.key === sort.key) ?? columns[4];
  const sortSummary = text(
    `${activeSortColumn.label} · ${sort.direction === "ascending" ? "升序" : "降序"}`,
    `${activeSortColumn.label} · ${sort.direction === "ascending" ? "Ascending" : "Descending"}`,
  );

  const renderConnection = useCallback((connection: ConnectionView, openId?: number) => {
    const outbound = policyName(connection);
    const identity = connection.process || connection.domain || connection.remote_ip || connection.target;
    const canCreateRule = connectionRuleCandidates(connection).length > 0;
    const menuOpen = openId === connection.id;
    const openMenu = (origin: HTMLElement, x?: number, y?: number) => {
      if (!canCreateRule) return;
      contextMenuOriginRef.current = origin;
      origin.focus({ preventScroll: true });
      const bounds = origin.getBoundingClientRect();
      setContextMenu({ connection, x: x ?? bounds.left, y: y ?? bounds.bottom });
    };
    const identitySource = connection.process
      ? `${connection.protocol.toUpperCase()} · ${connection.client || "—"}`
      : connection.domain
        ? text("按目标域名显示", "Shown by destination domain")
        : connection.remote_ip || connection.target
          ? text("按远端 IP 显示", "Shown by remote IP")
          : text("未识别连接", "Unidentified connection");
    return (
      <article
        className={`connection-row${menuOpen ? " is-context-active" : ""}`}
        key={connection.id}
        tabIndex={canCreateRule ? -1 : undefined}
        aria-label={text(`连接 ${identity || "未识别"}`, `Connection ${identity || "unidentified"}`)}
        onContextMenu={(event) => {
          if (!canCreateRule) return;
          event.preventDefault();
          openMenu(event.currentTarget, event.clientX, event.clientY);
        }}
        onKeyDown={(event) => {
          if (!canCreateRule || (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10"))) return;
          event.preventDefault();
          if (event.target instanceof HTMLButtonElement) openMenu(event.target);
          else {
            const bounds = event.currentTarget.getBoundingClientRect();
            openMenu(event.currentTarget, bounds.left + 42, bounds.top + 42);
          }
        }}
      >
        <div className="connection-process">
          {canCreateRule ? (
            <IconAction className="connection-process-action" aria-haspopup="menu" aria-expanded={menuOpen}
              label={text(`为 ${identity} 添加分流规则`, `Add routing rule for ${identity}`)}
              onPress={event => { if (event.target instanceof HTMLElement) openMenu(event.target); }}>
              <ProcessMark name={connection.process} />
              <Ellipsis className="connection-menu-dots" aria-hidden="true" size={17} />
            </IconAction>
          ) : <ProcessMark name={connection.process} />}
          <span>
            <Hint content={identity}><strong>{identity || text("未识别连接", "Unidentified connection")}</strong></Hint>
            <Hint content={identitySource}><small>{identitySource}</small></Hint>
          </span>
        </div>
        <div className="connection-destination">
          <Hint content={connection.domain || connection.remote_ip || connection.target}><strong>{connection.domain || connection.remote_ip || connection.target || "—"}</strong></Hint>
          <Hint content={connection.target}><small>{connection.remote_ip && connection.domain ? `${connection.remote_ip}:${connection.remote_port || ""}` : connection.target || "—"}</small></Hint>
        </div>
        <div className="connection-policy">
          <span className="connection-egress"><EgressIcon outbound={connection.outbound} /><Hint content={outbound}><strong>{outbound}</strong></Hint></span>
          <Hint content={connection.adapter}>
            <small>
              {connection.adapter
              ? <><span className="connection-actual-label">{text("实际出口：", "Actual egress: ")}</span>{connection.adapter}</>
              : connection.proxy_name ? text("代理转发", "Via proxy") : text("出口待建立", "Egress pending")}</small>
          </Hint>
        </div>
        <div className="connection-traffic">
          <span><ArrowUp size={17} aria-label={text("上传", "Uploaded")} /> {formatBytes(connection.bytes_up)}</span>
          <span><ArrowDown size={17} aria-label={text("下载", "Downloaded")} /> {formatBytes(connection.bytes_down)}</span>
        </div>
        <div className="connection-duration">
          <ConnectionDuration startedAt={connection.started_at} clock={durationClock} />
          <small>{formatClock(Date.parse(connection.started_at))}</small>
        </div>
      </article>
    );
  }, [durationClock, formatClock, policyName, text]);

  // Menu highlights are read inside mounted rows. Opening a menu or editing
  // a rule must not rebuild every virtual row or reset scroll measurements.
  const connectionList = useMemo(() => {
    const connectionRows = (items: readonly ConnectionView[], scope: string, child = false): VirtualRow[] => items.map(connection => ({
      key: `connection:${scope}/${connection.id}`,
      estimate: child ? 62 : 72,
      render: () => {
        const item = <OpenMenuId.Consumer>{id => renderConnection(connection, id)}</OpenMenuId.Consumer>;
        return child ? <div className="connection-group-children">{item}</div> : item;
      },
    }));

    const processRows = (group: typeof processGroups[number]): VirtualRow[] => {
      if (group.connections.length === 1) return connectionRows(group.connections, adapterFilter);
      const key = `${adapterFilter}/${group.key}`;
      const expanded = expandedProcesses.has(key);
      const render = () => {
        // Build display-only summaries lazily for groups in the visible window.
        const { targets, protocols, policies, adapters } = summarizeProcessRoutes(group.connections, policyName);
        const outbound = policyName(group.summary);
        return (
          <section className={`connection-process-group${expanded ? " is-expanded" : ""}`} key={group.key}>
            <Button variant="ghost" className="plain connection-row connection-group-toggle"
              aria-expanded={expanded}
              aria-label={text(`${expanded ? "收起" : "展开"} ${group.summary.process} 的 ${group.connections.length} 条连接`, `${expanded ? "Collapse" : "Expand"} ${group.summary.process}, ${group.connections.length} connections`)}
              onPress={() => toggleProcess(key)}>
              <span className="connection-process">
                <ChevronRight size={15} className="connection-group-chevron" />
                <ProcessMark name={group.summary.process} />
                <span>
                  <Hint content={group.summary.process}><strong>{group.summary.process}</strong></Hint>
                  <small>
                    <span className="connection-long">{text(`${group.connections.length} 条连接`, `${group.connections.length} connections`)}</span>
                    <span className="connection-short">{text(`${group.connections.length} 条连接`, `${group.connections.length} active`)}</span>
                    <span className="connection-expand-hint"> · {expanded ? text("点击收起", "Collapse") : text("点击展开", "Expand")}</span>
                  </small>
                </span>
              </span>
              <span className="connection-destination">
                <strong>{text(`${targets} 个目标`, `${targets} ${targets === 1 ? "target" : "targets"}`)}</strong>
                <small>{protocols}</small>
              </span>
              <span className="connection-policy">
                <span className="connection-egress">
                  <EgressIcon outbound={policies === 1 ? group.summary.outbound : "mixed"} />
                  <Hint content={policies === 1 ? outbound : undefined}><strong>{policies === 1 ? outbound : text(`${policies} 种出口策略`, `${policies} egress policies`)}</strong></Hint>
                </span>
                <Hint content={adapters}>
                  <small>{adapters || (group.connections.every(row => row.proxy_name)
                    ? text("代理转发", "Via proxy") : text("出口待建立", "Egress pending"))}</small>
                </Hint>
              </span>
              <span className="connection-traffic"><span><ArrowUp size={17} aria-label={text("上传", "Uploaded")} /> {formatBytes(group.summary.bytes_up)}</span><span><ArrowDown size={17} aria-label={text("下载", "Downloaded")} /> {formatBytes(group.summary.bytes_down)}</span></span>
              <span className="connection-duration"><ConnectionDuration startedAt={group.summary.started_at} clock={durationClock} /><small>{text("最长连接", "Longest")}</small></span>
            </Button>
          </section>
        );
      };
      const header = { key: `process:${key}`, estimate: 73, render };
      return expanded ? [header, ...connectionRows(group.connections, key, true)] : [header];
    };

    // selectConnections uses an exact adapter match. A filtered list has
    // just one heading and never needs to regroup its rows on a rate tick.
    const rows = groupProcesses ? processGroups.flatMap(processRows) : connectionRows(filtered, adapterFilter);
    if (adapterFilter && filtered.length) rows.unshift({
      key: `adapter:${adapterFilter}`, estimate: 38,
      render: () => <div className="connection-adapter-heading">
        <span className="connection-adapter-name">
          <Plug size={17} aria-hidden="true" />
          <Hint content={adapterFilter}><strong>{adapterFilter}</strong></Hint>
          <small>{text(`${filtered.length} 条连接`, filtered.length === 1 ? "1 connection" : `${filtered.length} connections`)}</small>
        </span>
        <AdapterSpeed name={adapterFilter} runtime={adapterRuntime} text={text} />
      </div>,
    });
    return <VirtualRows rows={rows} scrollRef={connectionListRef} />;
  }, [adapterFilter, adapterRuntime, durationClock, expandedProcesses, filtered, groupProcesses,
    policyName, processGroups, renderConnection, text, toggleProcess]);

  const searchHint = text("搜索进程、域名、IP、网卡或代理名称 (Ctrl+F)", "Search process, domain, IP, adapter, or proxy name (Ctrl+F)");
  return (
    <main className="connections-page">
      <PageHeader
        title={text("活动连接", "Active connections")}
        description={text(
          "按进程查看目标域名、远端 IP、实际出口网卡、分流策略与会话流量。",
          "Inspect destination domains, remote IPs, actual egress adapters, routing policy, and session traffic by process.",
        )}
        actions={<div className="connections-heading-actions">
          <SearchField className="hm-search" aria-label={text("搜索活动连接", "Search active connections")} value={query} onChange={input => setQuery(input)}>
            <Hint content={searchHint}>
              <SearchField.Group>
                <SearchField.SearchIcon />
                <SearchField.Input
                  ref={searchRef}
                  aria-keyshortcuts="Control+f"
                  aria-description={searchHint}
                  autoComplete="off"
                  spellCheck={false}
                  placeholder={text("搜索活动连接", "Search connections")} />
                <SearchField.ClearButton aria-label={text("清空搜索", "Clear search")} />
              </SearchField.Group>
            </Hint>
          </SearchField>
          <Toggle checked={live} label={text("实时刷新", "Live")} onChange={checked => setLive(checked)}>{text("实时刷新", "Live")}</Toggle>
          <IconAction isPending={refreshing} onPress={() => void load(true)} label={text("刷新", "Refresh")} variant="ghost">{refreshing ? <Spinner aria-hidden="true" size="sm" /> : <RefreshCw size={17} />}</IconAction>
        </div>}
      />

      <footer className="connection-summary">
        {preview && <span className="preview-sample">{text("预览 · 示例数据", "Preview · Sample data")}</span>}
        <Chip size="sm" variant="soft" key={!hasSnapshot ? "unknown" : engineRunning ? "running" : "stopped"}
          className="connection-engine-state motion-status-swap" color={loadError ? "warning" : engineRunning ? "success" : "default"}>
            {!hasSnapshot ? text("引擎状态未知", "Engine status unknown") : engineRunning ? text("聚合运行中", "Engine running") : text("聚合未运行", "Engine stopped")}
        </Chip>
        <span><Plug size={17} /> <strong>{hasSnapshot ? snapshot.connections.length : "—"}</strong> {text("条活动连接", "active")}</span>
        <span><ArrowUp size={17} /> <strong>{hasSnapshot ? formatBytes(totals.up) : "—"}</strong> {text("上传", "uploaded")}</span>
        <span><ArrowDown size={17} /> <strong>{hasSnapshot ? formatBytes(totals.down) : "—"}</strong> {text("下载", "downloaded")}</span>
        <small>{snapshot.sampled_at
          ? locale === "en" ? `Sampled ${new Date(snapshot.sampled_at).toLocaleTimeString("en-US")}` : `采样于 ${formatClock(Date.parse(snapshot.sampled_at))}`
          : text("等待 Core 遥测", "Waiting for Core telemetry")}</small>
      </footer>

      <ServiceAlert source="connections:load-error" message={loadError}
        title={hasSnapshot
          ? text("刷新失败，当前显示的是上次读取的连接。", "Refresh failed, showing the last successful sample.")
          : text("无法读取活动连接，暂时无法确认引擎状态。", "Unable to load connections or confirm engine status.")}
        retry={hasSnapshot ? () => void load(true) : undefined} pending={refreshing} />

      <Panel className={`connections-surface${loading || filtered.length === 0 ? " is-empty" : ""}`}>
        <div className="connection-view-toolbar">
          <span className="connection-view-result">
            <ListFilter size={17} />
            <span className="connection-long">{text(`显示 ${filtered.length} / ${snapshot.connections.length}`, `Showing ${filtered.length} of ${snapshot.connections.length}`)}</span>
            <span className="connection-short">{filtered.length} / {snapshot.connections.length}</span>
            <span id={sortStatusId} className="connection-sort-summary" role="status" aria-live="polite">
              {sortSummary}
              {sort.direction === "ascending" ? <ArrowUp size={13} /> : <ArrowDown size={13} />}
            </span>
          </span>
          <div className="connection-view-controls">
            <Toggle
              checked={groupProcesses}
              label={text("合并同名进程", "Group by process")}
              onChange={checked => setGroupProcesses(checked)}>{text("合并同名进程", "Group by process")}</Toggle>
            {groupProcesses && expandedProcesses.size > 0 && filtered.length > 0 && <Button size="sm" onPress={() => setExpandedProcesses(new Set())} variant="ghost">{text("全部收起", "Collapse all")}</Button>}
            {groupedByAdapter && (
              <div
                className="connection-adapter-filter"
                role="group"
                aria-label={text("适配器筛选", "Adapter filter")}
              >
                <span>{text("适配器", "Adapter")}</span>
                <Chip color="accent" variant="soft" size="sm"><Hint content={adapterFilter}><span>{adapterFilter}</span></Hint></Chip>
                <Button
                  size="sm"
                  aria-label={text(`清除适配器筛选 ${adapterFilter}`, `Clear adapter filter ${adapterFilter}`)}
                  onPress={() => setAdapterFilter("")}
                  variant="ghost"><X size={15} />
                  {text("清除", "Clear")}
                </Button>
              </div>
            )}
            <div className="egress-filter">
              <span>{text("出口策略", "Egress")}</span>
              <Choice label={text("按出口策略筛选", "Filter by egress policy")} value={outboundFilter}
                onChange={filter => setOutboundFilter(filter as ConnectionOutboundFilter)}
                items={[
                  { id: "all", label: text("全部出口", "All egress") },
                  { id: "aggregation", label: text("多网卡聚合", "Aggregated") },
                  { id: "direct", label: text("直连", "Direct") },
                  { id: "proxy", label: text("经代理转发", "Via proxy") },
                  ...(hasSingleAdapterRouting ? [{ id: "adapter", label: text("单网卡分流", "Single-NIC routing") }] : []),
                ]} />
            </div>
          </div>
        </div>
        <div className="connection-table-head" role="group" aria-label={text("连接排序", "Sort connections")}>
          {columns.map((column) => {
            const direction = sort.key === column.key ? sort.direction : undefined;
            const nextDirection = direction
              ? direction === "ascending" ? "descending" : "ascending"
              : column.defaultDirection;
            const sortAction = text(
              `按${column.label}${nextDirection === "ascending" ? "升序" : "降序"}排序`,
              `Sort ${column.label} ${nextDirection}`,
            );
            return (
              <span key={column.key}>
                <Tooltip delay={400}>
                  <ToggleButton size="sm" variant="ghost"
                    className={`plain connection-sort-button${direction ? " is-active" : ""}`}
                    aria-label={text(`按${column.label}排序`, `Sort by ${column.label}`)}
                    isSelected={Boolean(direction)}
                    aria-describedby={direction ? sortStatusId : undefined}
                    onPress={() => setSort({ key: column.key, direction: nextDirection })}
                  >
                    <span className={column.shortLabel ? "connection-long" : undefined}>{column.label}</span>
                    {column.shortLabel && <span className="connection-short">{column.shortLabel}</span>}
                    <span
                      className={`connection-sort-indicator${direction ? ` is-${direction}` : " is-idle"}`}
                      aria-hidden="true"
                    >
                      {direction ? <ArrowUp size={14} /> : <ArrowUpDown size={14} />}
                    </span>
                  </ToggleButton>
                  <Tooltip.Content>{sortAction}</Tooltip.Content>
                </Tooltip>
              </span>
            );
          })}
        </div>
        <div ref={connectionListRef} className="connection-list" role="region" aria-label={text("活动连接列表", "Active connections list")} tabIndex={0}>
          {loading ? (
            <div key="connections-loading" className="connections-empty motion-state-content"><span className="hm-loading" role="status"><Spinner aria-hidden="true" size="sm" />{text("正在读取实时连接", "Loading live connections")}</span></div>
          ) : !hasSnapshot ? (
            <div key="connections-unavailable" className="connections-empty motion-state-content">
              <ListTree size={22} />
              <strong>{text("活动连接暂不可用", "Active connections unavailable")}</strong>
              <span>{text("请刷新重试，当前无法确认引擎状态。", "Refresh to check the engine status again.")}</span>
              <Button size="sm" variant="secondary" isPending={refreshing} onPress={() => void load(true)}>
                {refreshing ? <Spinner aria-hidden="true" size="sm" /> : <RefreshCw size={16} />}{text("重试", "Retry")}
              </Button>
            </div>
          ) : !engineRunning ? (
            <div key="connections-stopped" className="connections-empty motion-state-content">
              <ListTree size={22} />
              <strong>{text("聚合引擎尚未运行", "The aggregation engine is not running")}</strong>
              <span>{text("启动聚合后，这里会实时显示本次会话正在处理的连接。", "Start aggregation to see the connections handled in this session.")}</span>
              {onShowHome && <Button onPress={onShowHome} variant="secondary" size="sm">{text("前往聚合", "Go to Aggregate")}</Button>}
            </div>
          ) : filtered.length === 0 ? (
            <div key={hasViewFilter ? "connections-no-match" : "connections-idle"} className="connections-empty motion-state-content">
              <Globe size={17} />
              <strong>{hasViewFilter ? text("没有符合当前筛选的连接", "No connections match the current filters") : text("当前没有活动连接", "No active connections")}</strong>
              <span>{hasViewFilter
                ? text("试试其他关键词，或清除筛选查看全部连接。", "Try another keyword or clear the filters to see all connections.")
                : text("短连接可能只会短暂出现；实时刷新会保留最新状态。", "Short-lived flows may appear briefly; live refresh keeps the view current.")}</span>
              {hasViewFilter && <Button size="sm" variant="secondary" onPress={clearFilters}>
                <X size={15} />{text("清除全部筛选", "Clear all filters")}
              </Button>}
            </div>
          ) : <OpenMenuId.Provider value={contextMenu?.connection.id}>{connectionList}</OpenMenuId.Provider>}
        </div>
      </Panel>

      <span
        ref={contextMenuTargetRef}
        className="connection-context-anchor"
        style={{ left: contextMenu?.x ?? 0, top: contextMenu?.y ?? 0 }}
        aria-hidden="true"
      />
      {contextMenu && <Dropdown.Popover isOpen triggerRef={contextMenuTargetRef} placement="bottom start" offset={4}
        className="connection-rule-menu"
        onOpenChange={open => {
          if (open) return;
          setContextMenu(null);
          // The flow can disappear from the virtual list during a refresh.
          const origin = contextMenuOriginRef.current;
          if (!origin?.isConnected) connectionListRef.current?.focus({ preventScroll: true });
        }}>
        <div className="connection-rule-menu-heading">{text("快速添加分流规则", "Quick add routing rule")}</div>
        <Dropdown.Menu autoFocus="first" aria-label={text("快速添加分流规则", "Quick add routing rule")}>
          {connectionRuleCandidates(contextMenu.connection).map(candidate => (
            <Dropdown.Item key={candidate.matchType} id={candidate.matchType} textValue={candidate.value}
              onAction={() => void openQuickRule(candidate, contextMenu.connection)}>
              {candidate.matchType === "process" ? <ListTree size={17} /> :
                candidate.matchType === "domain" ? <Globe size={17} /> : <Plug size={17} />}
              <span className="connection-rule-menu-item">
                <span>{text(`按${matchTypeLabel(candidate.matchType)}添加`, `Add by ${matchTypeLabel(candidate.matchType).toLocaleLowerCase()}`)}</span>
                <Hint content={candidate.value}><small>{candidate.value}</small></Hint>
              </span>
            </Dropdown.Item>
          ))}
        </Dropdown.Menu>
      </Dropdown.Popover>}

      <DialogBackdrop
        isOpen={quickRuleOpen}
        onOpenChange={open => {
          if (!open && !quickRuleSaving) {
            quickRuleRequest.current += 1;
            setQuickRuleOpen(false);
          }
        }}>
        <Modal.Container size="lg" placement="center">
          <Modal.Dialog className="routing-batch-dialog quick-rule-dialog">

            <Modal.Header><Modal.Heading className="routing-batch-title">{text("添加分流规则", "Add routing rule")}</Modal.Heading></Modal.Header>
            <Modal.Body>
              <Notice visible={!!quickRuleError} intent="error">{quickRuleError}</Notice>
              {quickRule && (
                <>
                  <div className="quick-rule-summary">
                    <Chip color="accent" variant="soft" size="sm">{matchTypeLabel(quickRule.matchType)}</Chip>
                    <Hint content={quickRule.value}><strong>{quickRule.value}</strong></Hint>
                    <small>{text("来自当前活动连接", "From the active connection")}</small>
                  </div>
                  <Choice className="quick-rule-field" label={text("出口策略", "Egress policy")} caption={text("出口策略", "Egress policy")}
                    value={quickRuleOutbound} disabled={quickRuleLoading || quickRuleSaving}
                    items={localOutbounds(quickRuleSnapshot.outbounds).map(({ id }) => ({ id, label: outboundLabel(id) }))}
                    onChange={changeQuickRuleOutbound} />
                  {quickRuleLoading ? (
                    <div className="quick-rule-status"><span className="hm-loading" role="status"><Spinner aria-hidden="true" size="sm" />{text("正在检查规则", "Checking rule")}</span></div>
                  ) : !quickRulePreview ? null : quickRulePreview.conflict_count ? (
                    <Notice intent="warning">
                      {text(
                        `已有相同${matchTypeLabel(quickRule.matchType)}规则指向${outboundLabel(quickRulePreview.items?.[0]?.existing_outbound ?? "")}；保存时只更新这一条。`,
                        `An identical ${matchTypeLabel(quickRule.matchType).toLocaleLowerCase()} rule currently uses ${outboundLabel(quickRulePreview.items?.[0]?.existing_outbound ?? "")}; only that rule will be updated.`,
                      )}
                    </Notice>
                  ) : quickRulePreview?.duplicate_count ? (
                    <Notice intent="info">
                      {text("这条规则和出口已经存在，不会重复添加。", "This rule and egress already exist; no duplicate will be added.")}
                    </Notice>
                  ) : quickRulePreview?.invalid_count ? (
                    <Notice intent="error">{quickRulePreview.items?.[0]?.message}</Notice>
                  ) : (
                    <small className="routing-batch-helper">{text(
                      "TUN 加载更改后，新规则只影响新连接。",
                      "Once loaded by TUN, the change applies to new connections.",
                    )}</small>
                  )}
                </>
              )}
            </Modal.Body>
            <Modal.Footer className="routing-batch-actions">
              <Button
                isDisabled={quickRuleSaving}
                onPress={() => {
                quickRuleRequest.current += 1;
                setQuickRuleOpen(false);
              }}
                variant="secondary"
                size="sm">{text("取消", "Cancel")}</Button>
              {!quickRulePreview && quickRuleError ? (
                <Button size="sm" onPress={() => changeQuickRuleOutbound(quickRuleOutbound)}>
                  <RefreshCw size={17} />{text("重新检查", "Retry check")}
                </Button>
              ) : <Button
                isDisabled={quickRuleLoading || quickRuleSaving || !quickRuleOutbound || !quickRulePreview || Boolean(quickRulePreview.invalid_count || quickRulePreview.duplicate_count)}
                onPress={() => void saveQuickRule()}
                size="sm">{quickRuleSaving ? <Spinner aria-hidden="true" size="sm" /> : <Plus size={17} />}
                {quickRulePreview?.conflict_count ? text("更新规则", "Update rule") : text("添加规则", "Add rule")}
              </Button>}
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>
    </main>
  );
}
