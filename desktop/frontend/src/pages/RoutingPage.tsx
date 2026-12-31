import "../theme/search-menu.css";
import "../theme/table.css";
import "./routing/rules.css";
import { ProxyServers } from "./routing/ProxyServers";
import { allowsProxy, proxyEndpoint, proxyOutbound, proxyRoute, proxyRouteLabel, proxyType } from "./routing/proxies";
import { Panel, DialogBackdrop } from "../components/ui/Surfaces";
import { ConfirmAction } from "../components/ui/ConfirmAction";
import { RuleTable, type DraftRule } from "./routing/RuleTable";
import { ProcessPicker } from "./routing/ProcessPicker";
import { useListShortcuts } from "../components/shell/useListShortcuts";
import { usePageActive } from "../components/shell/PageActivity";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Button, Checkbox, Chip, Description, Dropdown, FieldError, Input, Label, Modal, SearchField, Separator, Spinner, Tabs, TextArea, TextField, Tooltip } from "@heroui/react";
import { Notice } from "../components/ui/Notice";
import { Choice } from "../components/ui/Choice";
import { EgressIcon } from "../components/EgressIcon";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { AppWindow, ArrowDown, ArrowLeft, ArrowUpRight, ArrowUp, CircleCheck, Cloud, Ellipsis, Globe, PanelsTopLeft, Plug, Plus, RefreshCw, Save, Search, Trash2 } from "lucide-react";
import { IconAction } from "../components/ui/IconAction";
import { useTabReveal } from "../components/ui/useTabReveal";
import { appServices, type ProxyEdit, type ProxyServer, type RoutingBatchPreview, type RoutingDraft, type RoutingRule, type RoutingSnapshot } from "../platform/services";
import { RuleSetsPanel } from "../components/RuleSetsPanel";
import { PageHeader } from "../components/shell/PageHeader";
import { useI18n } from "../i18n/i18n";
import { isDesktopRuntime } from "../platform/runtime";
import { LatestSaveQueue } from "../platform/latestSaveQueue";
import { dynamicTarget, isRemoteExit, localOutbounds, matchesTarget, remoteTargets, type RemoteTarget, type GatewayExit } from "../state/multipath";
import {
  parseRoutingBatchValues,
  ROUTING_BATCH_MAX_VALUES,
  routingRuleIdentity,
} from "./routingBatch";
import { remoteRestartMessage, routingFeedback } from "./routingEffect";

type MatchType = "process" | "domain" | "ip";

function multipathHint(type: MatchType, target: RemoteTarget | undefined, text: (zh: string, en: string) => string) {
  if (target?.address === "dual") {
    return text("网关可访问公网 IPv4 和 IPv6，支持 TCP 和 UDP 的 80、443 及 1024–65535 端口。保存后启动或重启 TUN。",
      "The gateway supports public IPv4 and IPv6 on TCP and UDP ports 80, 443 and 1024–65535. Start or restart TUN after saving.");
  }
  if (target?.address === "public") {
    return text("匹配的公网 IPv4 流量经网关转发，支持 TCP 和 UDP 的 80、443 及 1024–65535 端口。保存后启动或重启 TUN。",
      "Matching public IPv4 traffic uses the gateway on TCP and UDP ports 80, 443 and 1024–65535. Start or restart TUN after saving.");
  }
  if (!target) {
    if (type === "process") return text("选择云端网关出口后，仅该进程访问配对 IP 的流量经过网关。其他 IP 沿用原规则。",
      "Gateway rules apply only to the paired IP for this process. Other IPs follow normal rules.");
    if (type === "domain") return text("网关规则包含子域名，解析结果须包含配对 IP。",
      "Gateway rules include subdomains. The domain must resolve to the paired IP.");
    return text("选择云端网关出口后，IP 将锁定为配对地址，仅允许指定的 TCP 端口。",
      "Selecting a gateway exit locks the IP and allows only the paired TCP port.");
  }
  const ip = target.ip;
  const tcp = `TCP ${target.port}`;
  if (type === "process") return text(
    `该进程通过网关访问 ${ip} 时仅允许 ${tcp}。该 IP 的其他 TCP 端口和 UDP 将被拒绝，其他 IP 仍按普通规则处理。`,
    `The gateway allows only ${tcp} on ${ip} for this process. Other TCP ports and UDP on this IP are blocked. Other IPs follow normal rules.`);
  if (type === "domain") return text(
    `网关规则对该域名和子域名仅允许访问 ${ip} 的 ${tcp}。解析到其他 IP 时拒绝连接，不改写目标。其他 TCP 端口和 UDP 均被拒绝。`,
    `A gateway rule covers the domain and its subdomains. Only ${tcp} on ${ip} is allowed. Other IPs are blocked without rewriting the destination. Other TCP ports and UDP are blocked.`);
  return text(`仅 ${ip} 的 TCP ${target.port} 经过云端网关。该 IP 的其他 TCP 端口和 UDP 将被拒绝。`,
    `Only TCP port ${target.port} on ${ip} uses the gateway. Other TCP ports and UDP on this IP are blocked.`);
}

const typeIcons = { process: <AppWindow size={17} />, domain: <Globe size={17} />, ip: <Plug size={17} /> };
const matchOrders = ["process,domain,ip", "process,ip,domain", "domain,process,ip", "domain,ip,process", "ip,process,domain", "ip,domain,process"];
const normalizeOrder = (order?: string[] | null) => matchOrders.includes(order?.join(",") ?? "") ? order!.join(",") : matchOrders[0];

const newID = () => globalThis.crypto?.randomUUID?.() ?? `rule-${Date.now()}-${Math.random()}`;

export const makeDrafts = (rules: RoutingRule[]): DraftRule[] =>
  rules.map((rule) => ({ ...rule, id: newID() }));

const serializeRule = ({ match_type, value, outbound, remote_target, dns_server, dns_query_type, disabled, priority }: RoutingRule): RoutingRule => ({
  match_type, value, outbound, ...(disabled ? { disabled } : {}), ...(priority ? { priority } : {}),
  ...(isRemoteExit(outbound) && remote_target ? { remote_target } : {}),
  ...(dns_server?.trim() ? { dns_server: dns_server.trim() } : {}),
  ...(dns_query_type && dns_query_type !== "both" ? { dns_query_type } : {}),
});

// Backend normalization can change priority or other editable fields. Row
// identity must remain stable so saved selections still refer to the same rule.
const ruleKey = (rule: RoutingRule) => routingRuleIdentity(rule.match_type, rule.value);

export const reconcileSavedDrafts = (saved: RoutingRule[], submitted: DraftRule[]): DraftRule[] => {
  const available = new Map<string, DraftRule[]>();
  submitted.forEach((draft) => {
    const key = ruleKey(draft);
    available.set(key, [...(available.get(key) ?? []), draft]);
  });
  return saved.map((rule) => {
    const matches = available.get(ruleKey(rule)) ?? [];
    const existing = matches.shift();
    if (matches.length > 0) available.set(ruleKey(rule), matches);
    else available.delete(ruleKey(rule));
    return { ...rule, id: existing?.id ?? newID() };
  });
};

const hasRevision = (snapshot: RoutingSnapshot) =>
  typeof snapshot?.revision === "string" && snapshot.revision.trim().length > 0;

const browserRoutingFixture = (): RoutingSnapshot | null => {
  if (!import.meta.env.DEV || isDesktopRuntime()) return null;
  const count = Math.max(0, Math.min(500, Number(new URLSearchParams(window.location.search).get("rules") ?? 60)));
  const types: MatchType[] = ["process", "domain", "ip"];
  return {
    revision: "preview-0",
    outbounds: [
      { id: "aggregation", label: "多网卡聚合" },
      { id: "direct", label: "直连" },
      { id: "reject", label: "拒绝连接" },
      { id: "nic_以太网", label: "以太网" },
      { id: "nic_WLAN", label: "WLAN" },
    ],
    rules: Array.from({ length: count }, (_, index) => {
      const type = types[index % types.length];
      return {
        match_type: type,
        value: type === "process"
          ? `application-${String(index + 1).padStart(2, "0")}.exe`
          : type === "domain"
            ? `service-${index + 1}.example.com`
            : `10.${Math.floor(index / 256)}.${index % 256}.0/24`,
        outbound: index % 4 === 0 ? "direct" : index % 4 === 1 ? "nic_以太网" : "aggregation",
      };
    }),
    restart_required: false,
  };
};

export function RoutingPage({ onOpenGateway, onBack, gatewayExit }: { onOpenGateway?: (trigger: Element) => void; onBack?: () => void; gatewayExit?: GatewayExit }) {
  const [ruleView, setRuleView] = useState<"manual" | "sets" | "proxies">("manual");
  const page = useTabReveal<HTMLElement>(ruleView === "manual" ? 0 : ruleView === "proxies" ? 1 : 2, ":scope > :is(.routing-workspace, .upstream-panel, .routing-rulesets-surface)");
  const pageActive = usePageActive();
  const heading = useRef<HTMLHeadingElement>(null);
  const fromGateway = pageActive && !!onBack;
  useLayoutEffect(() => {
    if (!fromGateway) return;
    setRuleView("manual");
    heading.current?.focus({ preventScroll: true });
  }, [fromGateway]);
  const { locale, t } = useI18n();
  const text = useCallback((zh: string, en: string) => locale === "en" ? en : zh, [locale]);
  const matchLabels = useMemo<Record<MatchType, string>>(() => ({
    process: t("routing_tab_process"),
    domain: t("routing_tab_domain"),
    ip: t("routing_tab_ip"),
  }), [t]);
  const typeName = (kind: string) => kind === "ip" ? "IP" : kind === "domain" ? text("域名", "Domain") : text("进程", "Process");
  const placeholders = useMemo<Record<MatchType, string>>(() => ({
    process: t("routing_placeholder_process"),
    domain: t("routing_placeholder_domain"),
    ip: t("routing_placeholder_ip"),
  }), [t]);
  const [matchOrder, setMatchOrder] = useState(matchOrders[0]);
  const orderRef = useRef(matchOrders[0]);
  const [rules, setRules] = useState<DraftRule[]>([]);
  const [outbounds, setOutbounds] = useState<RoutingSnapshot["outbounds"]>([]);
  const [proxies, setProxies] = useState<ProxyServer[]>([]);
  const proxyOptions = useMemo(() => [
    { id: "none", label: text("不使用代理", "No proxy") },
    ...proxies.map(p => ({ id: p.id, label: p.name, description: proxyType(p) + " · " + proxyEndpoint(p) })),
  ], [proxies, text]);
  const [activeType, setActiveType] = useState<MatchType>("process");
  const [filter, setFilter] = useState("");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [newValue, setNewValue] = useState("");
  const [newDNSServer, setNewDNSServer] = useState("");
  const [newDNSQueryType, setNewDNSQueryType] = useState("both");
  const [newExit, setNewExit] = useState<{ id: string; target?: string }>({ id: "aggregation" });
  const newOutbound = newExit.id;
  const newRoute = proxyRoute(newOutbound);
  const targets = useMemo(() => remoteTargets(outbounds), [outbounds]);
  const pinned = targets.get(newOutbound);
  const staleSelection = isRemoteExit(newOutbound) && (!pinned || pinned.address !== newExit.target);
  const lockIP = activeType === "ip" && isRemoteExit(newOutbound) && !dynamicTarget(newExit.target);
  const composerValue = lockIP ? newExit.target?.split(":")[0] ?? "" : newValue;
  const targetMismatch = useCallback((rule: RoutingRule) => !rule.disabled && isRemoteExit(rule.outbound)
    && !matchesTarget(rule, targets.get(rule.outbound)), [targets]);
  const draftError = useCallback((rule: DraftRule) => targetMismatch(rule)
    ? text("网关目标不匹配，请重选出口或禁用该规则。", "Gateway target mismatch. Reselect the exit or disable the rule.")
    : rule.error, [targetMismatch, text]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [checkingOutbounds, setCheckingOutbounds] = useState(false);
  const [savedAt, setSavedAt] = useState("");
  const [pendingSave, setPendingSave] = useState(false);
  const [engineRuntime, setEngineRuntime] = useState({ phase: "stopped", mode: "tun" });
  const tunRunning = engineRuntime.mode === "tun" && ["running", "degraded"].includes(engineRuntime.phase);
  const [restartRequirement, setRestartRequirement] = useState({ required: false, reason: "" });
  const [reloadOpen, setReloadOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [processOpen, setProcessOpen] = useState(false);
  const [importPreview, setImportPreview] = useState<RoutingDraft | null>(null);
  const [importPreviewOpen, setImportPreviewOpen] = useState(false);
  const [importError, setImportError] = useState("");
  const [batchOpen, setBatchOpen] = useState(false);
  const [batchType, setBatchType] = useState<MatchType>("domain");
  const [batchOutbound, setBatchOutbound] = useState("aggregation");
  const batchRoute = proxyRoute(batchOutbound);
  const [batchText, setBatchText] = useState("");
  const [batchPreview, setBatchPreview] = useState<RoutingBatchPreview | null>(null);
  const batchRequest = useRef(0);
  const [batchChecking, setBatchChecking] = useState(false);
  const [batchApplying, setBatchApplying] = useState(false);
  const [replaceBatchConflicts, setReplaceBatchConflicts] = useState(false);
  const batchValueCount = useMemo(() => parseRoutingBatchValues(batchText, batchType).length, [batchText, batchType]);
  const loaded = useRef(false);
  const loadRequest = useRef(0);
  const catalogRevision = useRef(0);
  const runtimeRequest = useRef(0);
  const backendRevision = useRef("");
  const [revisionMissing, setRevisionMissing] = useState(false);
  const versionNotice = text("没有收到有效的规则版本。请先导出需要保留的编辑，再重新载入。", "Missing rule version. Export any edits you want to keep, then reload.");
  const revisionError = useRef(versionNotice);
  revisionError.current = versionNotice;
  const rulesRef = useRef<DraftRule[]>([]);
  const editRevision = useRef(0);
  const submittedRevision = useRef(-1);
  const autosaveTimer = useRef<number>(undefined);
  const validationSequence = useRef(new Map<string, symbol>());
  const validationTimers = useRef(new Map<string, number>());
  const clearValidation = useCallback(() => {
    validationTimers.current.forEach(timer => window.clearTimeout(timer));
    validationTimers.current.clear();
    validationSequence.current.clear();
  }, []);
  const saveQueue = useRef<LatestSaveQueue<{ rules: RoutingRule[]; order: string[] }, RoutingSnapshot>>(undefined);
  if (!saveQueue.current) {
    saveQueue.current = new LatestSaveQueue(async (next) => {
      if (!backendRevision.current) throw new Error(revisionError.current);
      const snapshot = await appServices.routing.save(next.rules, next.order, backendRevision.current);
      // No receipt means we do not know which draft the Agent committed.
      // Keep the editor intact and do not replay a queued save blindly.
      if (!hasRevision(snapshot)) {
        backendRevision.current = "";
        setRevisionMissing(true);
        throw new Error(revisionError.current);
      }
      backendRevision.current = snapshot.revision;
      return snapshot;
    });
  }
  const addRuleInputRef = useRef<HTMLInputElement>(null);
  const composeButtonRef = useRef<HTMLButtonElement>(null);
  const filterRef = useRef<HTMLInputElement>(null);
  const [composing, setComposing] = useState(false);
  // Never replace an unfinished draft. The current routing snapshot must
  // still authorize this exact pair before Add becomes available.
  useEffect(() => {
    if (!fromGateway || !gatewayExit || newValue || (composing && newOutbound !== "aggregation")) return;
    setNewExit(gatewayExit);
    setActiveType("process");
    setFilter("");
    setComposing(true);
  }, [fromGateway, gatewayExit]);
  const showComposer = useCallback(() => {
    setComposing(true);
    addRuleInputRef.current?.focus();
  }, []);
  useEffect(() => {
    if (composing) addRuleInputRef.current?.focus();
  }, [composing]);

  useListShortcuts(pageActive && ruleView === "manual", filterRef, showComposer);

  const addRulePending = useRef(false);
  const { notify: pushNotification } = useAppNotifications();

  const notify = useCallback((title: string, message: string, intent: "success" | "error" | "warning" | "info" = "info") => {
    pushNotification({ title, message, intent, dedupeKey: `routing:${intent}:${title}` });
  }, [pushNotification]);

  const applyResult = useCallback((snapshot: RoutingSnapshot) => {
    ++catalogRevision.current;
    setRestartRequirement({
      required: snapshot.restart_required,
      reason: snapshot.restart_reason ?? "",
    });
    return routingFeedback(snapshot, engineRuntime.phase, engineRuntime.mode, text);
  }, [engineRuntime.mode, engineRuntime.phase, text]);

  const refreshRuntime = useCallback(() => {
    const request = ++runtimeRequest.current;
    void appServices.engine.snapshot().then(engine => {
      if (request === runtimeRequest.current) setEngineRuntime({ phase: engine.phase, mode: engine.mode });
    }).catch(() => undefined);
  }, []);

  // A slow read for an earlier exit must not restore its restart banner
  // after a later save, including when the user switches back to the original.
  const refreshCatalog = useCallback((reportError = false) => {
    const request = ++catalogRevision.current;
    void appServices.routing.snapshot().then(snapshot => {
      if (request !== catalogRevision.current || !hasRevision(snapshot)) return;
      setOutbounds(snapshot.outbounds ?? []);
      setRestartRequirement({ required: snapshot.restart_required, reason: snapshot.restart_reason ?? "" });
    }).catch(error => {
      if (reportError && request === catalogRevision.current) {
        notify(text("无法刷新生效状态", "Unable to refresh apply status"), String(error), "warning");
      }
    });
  }, [notify, text]);

  const load = useCallback(async (quiet = false) => {
    const request = ++loadRequest.current;
    const catalog = ++catalogRevision.current;
    const revision = editRevision.current;
    if (!quiet) setLoading(true);
    refreshRuntime();
    try {
      const snapshot = await appServices.routing.snapshot();
      if (request !== loadRequest.current || revision !== editRevision.current) return;
      if (!hasRevision(snapshot)) {
        backendRevision.current = "";
        setRevisionMissing(true);
        return;
      }
      setRevisionMissing(false);
      clearValidation();
      backendRevision.current = snapshot.revision;
      setProxies(snapshot.proxies ?? []);
      orderRef.current = normalizeOrder(snapshot.match_order);
      setMatchOrder(orderRef.current);
      const available = new Set((snapshot.outbounds ?? []).map((outbound) => outbound.id));
      const nextRules = reconcileSavedDrafts(snapshot.rules ?? [], rulesRef.current).map((rule) => rule.disabled ||
        isRemoteExit(rule.outbound) || available.has(proxyRoute(rule.outbound).base)
        ? rule
        : {
            ...rule,
            error: text(
              `出口 ${proxyRoute(rule.outbound).base.replace(/^nic_/, "")} 未启用或当前不可用`,
              `Outbound ${proxyRoute(rule.outbound).base.replace(/^nic_/, "")} is disabled or unavailable`,
            ),
          });
      rulesRef.current = nextRules;
      setRules(nextRules);
      if (catalog === catalogRevision.current) {
        setOutbounds(snapshot.outbounds ?? []);
        setRestartRequirement({ required: snapshot.restart_required, reason: snapshot.restart_reason ?? "" });
      }
      setPendingSave(false);
      setSavedAt(new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }));
      loaded.current = true;
    } catch (error) {
      if (quiet || request !== loadRequest.current) return;
      const fixture = loaded.current ? null : browserRoutingFixture();
      if (fixture) {
        backendRevision.current = fixture.revision;
        setRevisionMissing(false);
        const nextRules = makeDrafts(fixture.rules ?? []);
        rulesRef.current = nextRules;
        setRules(nextRules);
        setOutbounds(fixture.outbounds ?? []);
        setSavedAt("");
        loaded.current = true;
      } else {
        notify(text("无法读取分流规则", "Unable to load routing rules"), error instanceof Error ? error.message : String(error), "error");
      }
    } finally {
      if (!quiet && request === loadRequest.current) setLoading(false);
    }
  }, [clearValidation, notify, refreshRuntime, text]);

  const localEdits = useRef(false);
  localEdits.current = pendingSave || saving;
  useEffect(() => {
    if (pageActive && !localEdits.current) void load(loaded.current);
  }, [load, pageActive]);

  // TUN and the available exits can change while the window is in the
  // background. Keep local rule drafts intact when refreshing both.
  useEffect(() => {
    if (!pageActive) return;
    const refresh = () => {
      refreshRuntime();
      refreshCatalog();
    };
    const changed = () => { if (localEdits.current) refresh(); };
    // A new gateway exit may have been paired while the editor was hidden.
    // Only refresh the catalog when a full reload would replace local edits.
    changed();
    window.addEventListener("focus", refresh);
    window.addEventListener("hypomux:config-changed", changed);
    return () => {
      catalogRevision.current++;
      runtimeRequest.current++;
      window.removeEventListener("focus", refresh);
      window.removeEventListener("hypomux:config-changed", changed);
    };
  }, [pageActive, refreshCatalog, refreshRuntime]);

  useEffect(() => {
    const changed = () => {
      if (pendingSave || saving) {
        notify(text("分流配置已更新", "Routing configuration changed"), text("当前仍有本地编辑，请先核对最新规则，以免覆盖其他修改。", "Local edits are pending. Review the latest rules before overwriting other changes."), "warning");
      } else {
        void load();
      }
    };
    window.addEventListener("hypomux:config-changed", changed);
    return () => window.removeEventListener("hypomux:config-changed", changed);
  }, [load, pendingSave, saving, notify, text]);

  useEffect(() => () => {
    if (autosaveTimer.current !== undefined) window.clearTimeout(autosaveTimer.current);
    clearValidation();
    batchRequest.current++;
  }, [clearValidation]);

  const applyRules = useCallback((next: DraftRule[], markDirty = false) => {
    rulesRef.current = next;
    setRules(next);
    if (markDirty) {
      editRevision.current += 1;
      setPendingSave(true);
    }
  }, []);

  const validateDraft = useCallback(async (draft: DraftRule) => {
    const sequence = Symbol();
    validationSequence.current.set(draft.id, sequence);
    try {
      if (!Number.isInteger(draft.priority ?? 0) || (draft.priority ?? 0) < 0 || (draft.priority ?? 0) > 999) {
        throw new Error(text("优先级必须是 0–999 的整数", "Priority must be an integer from 0 to 999"));
      }
      const currentRules = rulesRef.current
        .filter((item) => item.id !== draft.id)
        .map(serializeRule);
      const result = await appServices.routing.validate(serializeRule(draft), currentRules);
      if (validationSequence.current.get(draft.id) !== sequence) return;
      const next = rulesRef.current.map((item) =>
        item.id === draft.id
          ? { ...item, ...result.rule, validating: false, error: result.valid ? undefined : result.message, dirty: true }
          : item);
      applyRules(next);
    } catch (error) {
      if (validationSequence.current.get(draft.id) !== sequence) return;
      const next = rulesRef.current.map((item) =>
        item.id === draft.id
          ? { ...item, validating: false, error: error instanceof Error ? error.message : String(error), dirty: true }
          : item);
      applyRules(next);
    }
  }, [applyRules, text]);

  const updateRule = useCallback((id: string, patch: Partial<RoutingRule>) => {
    validationSequence.current.delete(id);
    let nextDraft: DraftRule | undefined;
    const next = rulesRef.current.map((item) => {
      if (item.id !== id) return item;
      nextDraft = { ...item, ...patch, validating: true, error: undefined, dirty: true };
      return nextDraft;
    });
    applyRules(next, true);
    const existingTimer = validationTimers.current.get(id);
    if (existingTimer !== undefined) window.clearTimeout(existingTimer);
    const timer = window.setTimeout(() => {
      validationTimers.current.delete(id);
      if (nextDraft) void validateDraft(nextDraft);
    }, 180);
    validationTimers.current.set(id, timer);
  }, [applyRules, validateDraft]);

  const saveRules = useCallback(async (showToast = false) => {
    if (showToast && autosaveTimer.current !== undefined) {
      window.clearTimeout(autosaveTimer.current);
      autosaveTimer.current = undefined;
    }
    const submitted = rulesRef.current.map((rule) => ({ ...rule }));
    const submittedEditRevision = editRevision.current;
    const invalid = submitted.find((rule) => rule.validating || draftError(rule) || !rule.value.trim());
    if (invalid) {
      if (showToast) notify(
        text("尚未保存", "Not saved"),
        draftError(invalid) || text("请等待规则校验完成", "Please wait for rule validation to finish"),
        "error",
      );
      return false;
    }
    setSaving(true);
    submittedRevision.current = submittedEditRevision;
    const queue = saveQueue.current!;
    const handle = queue.enqueue(
      { rules: submitted.map(serializeRule), order: orderRef.current.split(",") },
    );
    try {
      const snapshot = await handle.done;
      if (!queue.isCurrent(handle.revision) || submittedEditRevision !== editRevision.current) return true;
      const savedRules = reconcileSavedDrafts(snapshot.rules ?? [], submitted);
      applyRules(savedRules);
      setOutbounds(snapshot.outbounds ?? []);
      const applied = applyResult(snapshot);
      setSavedAt(new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }));
      setPendingSave(false);
      if (showToast) notify(
        text("规则已保存", "Rules saved"),
        applied.message,
        applied.intent,
      );
      return true;
    } catch (error) {
      if (queue.isCurrent(handle.revision)) {
        notify(text("保存失败", "Save failed"), error instanceof Error ? error.message : String(error), "error");
      }
      return false;
    } finally {
      if (queue.isCurrent(handle.revision)) setSaving(false);
    }
  }, [applyResult, applyRules, draftError, notify, text]);

  useEffect(() => {
    if (!loaded.current || !backendRevision.current || !pendingSave || reloadOpen || loading || importPreviewOpen || batchOpen ||
        rules.some((rule) => rule.validating || draftError(rule))) {
      return;
    }
    autosaveTimer.current = window.setTimeout(() => {
      autosaveTimer.current = undefined;
      // An explicit save may already have failed before this timer fires.
      // Retry only after an edit or an explicit click on Save changes.
      if (!backendRevision.current || submittedRevision.current === editRevision.current) return;
      void saveRules(false);
    }, 700);
    return () => {
      if (autosaveTimer.current !== undefined) {
        window.clearTimeout(autosaveTimer.current);
        autosaveTimer.current = undefined;
      }
    };
  }, [pendingSave, rules, saveRules, reloadOpen, loading, importPreviewOpen, batchOpen, draftError]);

  const addRule = useCallback(async (value = composerValue, type: MatchType = activeType) => {
    if (addRulePending.current || staleSelection) return;
    addRulePending.current = true;
    try {
      const candidate: DraftRule = {
        id: newID(),
        match_type: type,
        value,
        outbound: newOutbound,
        ...(pinned ? { remote_target: pinned.address } : {}),
        ...(type !== "ip" && newDNSServer.trim() ? { dns_server: newDNSServer.trim() } : {}),
        ...(type !== "ip" && newDNSQueryType !== "both" ? { dns_query_type: newDNSQueryType } : {}),
        validating: true,
        dirty: true,
      };
      const result = await appServices.routing.validate(
        serializeRule(candidate),
        rulesRef.current.map(serializeRule),
      );
      if (!result.valid) {
        notify(
          result.duplicate ? text("规则已存在", "Rule already exists") : text("规则格式无效", "Invalid rule format"),
          result.message || text("请检查匹配值", "Check the match value"),
          "error",
        );
        return;
      }
      applyRules([...rulesRef.current, { ...candidate, ...result.rule, validating: false }], true);
      if (pinned) setNewExit(current => current === newExit ? { id: "aggregation" } : current);
      setNewValue((current) => current === value ? "" : current);
      setNewDNSServer("");
      setNewDNSQueryType("both");
    } catch (error) {
      notify(text("添加规则失败", "Unable to add rule"), String(error), "error");
    } finally {
      addRulePending.current = false;
    }
  }, [activeType, applyRules, newExit, newOutbound, composerValue, newDNSServer, newDNSQueryType, pinned, staleSelection, notify, text]);

  const importRules = useCallback(async () => {
    try {
      const preview = await appServices.routing.importRules();
      if (!preview) return;
      setImportError("");
      setImportPreview(preview);
      setImportPreviewOpen(true);
    } catch (error) {
      notify(text("导入失败", "Import failed"), error instanceof Error ? error.message : String(error), "error");
    }
  }, [notify, text]);

  const confirmImport = useCallback(async () => {
    if (!importPreview || saveQueue.current!.isPending()) return;
    // Keep the existing draft until the Agent commits the replacement.
    // A failed import must not schedule a second write of the old rules.
    setImportError("");
    const imported = makeDrafts(importPreview.rules ?? []);
    setSaving(true);
    const queue = saveQueue.current!;
    const importedEditRevision = ++editRevision.current;
    const handle = queue.enqueue({ rules: importPreview.rules ?? [], order: normalizeOrder(importPreview.match_order).split(",") });
    try {
      const saved = await handle.done;
      if (!queue.isCurrent(handle.revision) || importedEditRevision !== editRevision.current) return;
      clearValidation();
      applyRules(reconcileSavedDrafts(saved.rules ?? [], imported));
      setOutbounds(saved.outbounds ?? []);
      orderRef.current = normalizeOrder(saved.match_order ?? orderRef.current.split(","));
      setMatchOrder(orderRef.current);
      const applied = applyResult(saved);
      setImportPreviewOpen(false);
      setSavedAt(new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }));
      setSelected(new Set());
      setPendingSave(false);
      notify(
        text("导入完成", "Import complete"),
        applied.message,
        applied.intent,
      );
    } catch (error) {
      if (queue.isCurrent(handle.revision) && importedEditRevision === editRevision.current) {
        setImportError(error instanceof Error ? error.message : String(error));
      }
    } finally {
      if (queue.isCurrent(handle.revision)) setSaving(false);
    }
  }, [applyResult, applyRules, clearValidation, importPreview, notify, text]);

  const invalidateBatch = useCallback(() => {
    batchRequest.current++;
    setBatchChecking(false);
    setBatchPreview(null);
    setReplaceBatchConflicts(false);
  }, []);

  const closeBatch = () => {
    if (batchApplying) return;
    invalidateBatch();
    setBatchOpen(false);
  };

  const openBatch = useCallback(() => {
    setBatchType(activeType);
    setBatchOutbound(isRemoteExit(newOutbound) ? "aggregation" : newOutbound);
    setBatchText("");
    invalidateBatch();
    setBatchOpen(true);
  }, [activeType, invalidateBatch, newOutbound]);

  const previewBatch = useCallback(async () => {
    const values = parseRoutingBatchValues(batchText, batchType);
    if (values.length === 0) {
      notify(text("没有可检查的内容", "Nothing to check"), text("请先输入至少一个匹配值。", "Enter at least one match value."), "error");
      return;
    }
    if (values.length > ROUTING_BATCH_MAX_VALUES) {
      notify(
        text("批量内容过多", "Batch is too large"),
        text(`单次最多添加 ${ROUTING_BATCH_MAX_VALUES} 条，当前识别到 ${values.length} 条。`, `A batch can contain up to ${ROUTING_BATCH_MAX_VALUES} values; ${values.length} were found.`),
        "error",
      );
      return;
    }
    const request = ++batchRequest.current;
    setBatchChecking(true);
    try {
      const preview = await appServices.routing.previewBatch(
        batchType,
        values,
        batchOutbound,
        rulesRef.current.map(serializeRule),
      );
      if (request === batchRequest.current) setBatchPreview({ ...preview, items: preview.items ?? [] });
    } catch (error) {
      if (request !== batchRequest.current) return;
      setBatchPreview(null);
      notify(text("批量检查失败", "Batch check failed"), error instanceof Error ? error.message : String(error), "error");
    } finally {
      if (request === batchRequest.current) setBatchChecking(false);
    }
  }, [batchOutbound, batchText, batchType, notify, text]);

  const confirmBatch = useCallback(async () => {
    if (!batchPreview || batchPreview.invalid_count > 0 || saveQueue.current!.isPending()) return;
    const accepted = (batchPreview.items ?? []).filter((item) =>
      item.status === "add" || (replaceBatchConflicts && item.status === "conflict"));
    if (accepted.length === 0) {
      notify(text("没有需要添加的规则", "No rules to add"), text("输入内容均已存在或被跳过。", "All values already exist or were skipped."));
      return;
    }
    const invalidDraft = rulesRef.current.find((rule) => rule.validating || draftError(rule) || !rule.value.trim());
    if (invalidDraft) {
      notify(
        text("暂时不能批量保存", "Cannot save the batch yet"),
        draftError(invalidDraft) || text("请先完成当前列表中的规则校验。", "Finish validating the current rules first."),
        "error",
      );
      return;
    }

    if (autosaveTimer.current !== undefined) {
      window.clearTimeout(autosaveTimer.current);
      autosaveTimer.current = undefined;
    }
    const previous = rulesRef.current;
    const replacementKeys = new Set(
      accepted
        .filter((item) => item.status === "conflict")
        .map((item) => routingRuleIdentity(item.rule.match_type, item.rule.value)),
    );
    const previousByIdentity = new Map(previous.map((rule) => [routingRuleIdentity(rule.match_type, rule.value), rule]));
    const next = [
      ...previous.filter((rule) => !replacementKeys.has(routingRuleIdentity(rule.match_type, rule.value))),
      ...accepted.map((item) => {
        const existing = previousByIdentity.get(routingRuleIdentity(item.rule.match_type, item.rule.value));
        return existing
          ? { ...item.rule, disabled: existing.disabled, priority: existing.priority, id: existing.id, dirty: true }
          : { ...item.rule, id: newID(), dirty: true };
      }),
    ];
    setSaving(true);
    setBatchApplying(true);
    const queue = saveQueue.current!;
    const batchEditRevision = ++editRevision.current;
    const handle = queue.enqueue({ rules: next.map(serializeRule), order: orderRef.current.split(",") });
    try {
      const saved = await handle.done;
      if (!queue.isCurrent(handle.revision) || batchEditRevision !== editRevision.current) return;
      applyRules(reconcileSavedDrafts(saved.rules ?? [], next));
      setOutbounds(saved.outbounds ?? []);
      orderRef.current = normalizeOrder(saved.match_order ?? orderRef.current.split(","));
      setMatchOrder(orderRef.current);
      const applied = applyResult(saved);
      setSavedAt(new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }));
      setPendingSave(false);
      setSelected(new Set());
      setActiveType(batchType);
      setNewExit(current => isRemoteExit(current.id) ? { id: "aggregation" } : current);
      setBatchOpen(false);
      notify(
        text("批量添加完成", "Batch added"),
        applied.message,
        applied.intent,
      );
    } catch (error) {
      if (queue.isCurrent(handle.revision) && batchEditRevision === editRevision.current) {
        notify(text("批量保存失败", "Batch save failed"), error instanceof Error ? error.message : String(error), "error");
      }
    } finally {
      if (queue.isCurrent(handle.revision)) {
        setSaving(false);
        setBatchApplying(false);
      }
    }
  }, [applyResult, applyRules, batchPreview, batchType, draftError, notify, replaceBatchConflicts, text]);

  const activeRules = useMemo(() => rules.filter((rule) => {
    if (rule.match_type !== activeType) return false;
    const keyword = filter.trim().toLowerCase();
    const { base, proxy } = proxyRoute(rule.outbound);
    return !keyword || rule.value.toLowerCase().includes(keyword) || rule.remote_target?.includes(keyword) ||
      rule.dns_server?.toLowerCase().includes(keyword) ||
      proxies.find(p => p.id === proxy)?.name.toLowerCase().includes(keyword) ||
      (outbounds ?? []).find((outbound) => outbound.id === base)?.label.toLowerCase().includes(keyword);
  }), [activeType, filter, outbounds, proxies, rules]);

  // Filtering, a background refresh or editing a match can hide a selected row.
  // Destructive actions must only target what the user can still see.
  useEffect(() => {
    setSelected((previous) => {
      if (previous.size === 0) return previous;
      const remaining = activeRules.filter((rule) => previous.has(rule.id)).map((rule) => rule.id);
      return remaining.length === previous.size ? previous : new Set<string>(remaining);
    });
  }, [activeRules]);

  // Keep named exits short in narrow rule cells. The picker still shows
  // their endpoint and capability, and the stable ID remains the value.
  const gateways = useMemo(() => {
    const labels = new Map<string, { name: string; endpoint?: string }>();
    for (const { id, label } of outbounds ?? []) {
      if (!id.startsWith("remote_gw_") || !label || label === id) continue;
      const named = /^(.+) · (\d+(?:\.\d+){3}:\d+)$/.exec(label);
      labels.set(id, { name: named?.[1] ?? label, endpoint: named?.[2] });
    }
    const names = Array.from(labels.values(), item => item.name);
    for (const [id, item] of labels) {
      if (names.indexOf(item.name) !== names.lastIndexOf(item.name)) item.name += " · " + id.slice(-6);
    }
    return labels;
  }, [outbounds]);

  const outboundLabel = useCallback((id: string) => {
    if (id === "aggregation") return t("routing_outbound_aggregation");
    if (id === "direct") return t("routing_outbound_direct");
    if (id === "reject") return t("routing_outbound_reject");
    if (isRemoteExit(id)) {
      const server = gateways.get(id)?.name;
      if (server) {
        return text(`云端网关 · ${server}`, `Cloud Gateway · ${server}`);
      }
      if (targets.get(id)?.address === "dual") return text("云端网关 · 双栈", "Cloud Gateway · Dual stack");
      if (targets.get(id)?.address === "public") return text("云端网关 · 公网", "Cloud Gateway · Public");
      const name = id.startsWith("remote_gw_") ? targets.get(id)?.address ?? id : id;
      return text(`云端网关 · ${name}`, `Cloud Gateway · ${name}`);
    }
    return (outbounds ?? []).find((outbound) => outbound.id === id)?.label ?? id.replace(/^nic_/, "");
  }, [outbounds, t, text, targets, gateways]);

  const fullOutboundLabel = (id: string) => proxyRouteLabel(id, proxies, outboundLabel, text);

  const egressOptions = useMemo(() => localOutbounds(outbounds).map(({ id }) => ({ id, label: outboundLabel(id) })), [outboundLabel, outbounds]);
  const manualOptions = useMemo(() => [
    ...egressOptions,
    ...Array.from(targets, ([id, { address }]) => ({
      id, label: outboundLabel(id), description: [gateways.get(id)?.endpoint, address === "dual" ? "IPv4 + IPv6 · TCP / UDP" :
        address === "public" ? "IPv4 · TCP / UDP" : text(`仅 TCP ${address}`, `TCP ${address} only`)].filter(Boolean).join(" · "),
    })),
  ], [egressOptions, outboundLabel, targets, text, gateways]);
  const proxyEgress = useMemo(() => egressOptions.filter(o => allowsProxy(o.id)).map(o =>
    o.id === "direct" ? { ...o, label: text("系统默认网卡", "System interface") } : o
  ), [egressOptions, text]);
  const saveProxy = async (edit: ProxyEdit, revision: string) => {
    if (!revision || localEdits.current) throw new Error(versionNotice);
    const saved = await appServices.routing.saveProxy(edit, revision);
    if (!hasRevision(saved)) {
      setRevisionMissing(true);
      throw new Error(versionNotice);
    }
    ++loadRequest.current;
    backendRevision.current = saved.revision;
    setProxies(saved.proxies ?? []);
    setOutbounds(saved.outbounds ?? []);
    if (edit.delete && newRoute.proxy === edit.id) setNewExit({ id: newRoute.base });
    if (saved.published && !saved.restart_required && tunRunning) {
      notify(text("代理已更新", "Proxy updated"), text("新连接将使用新配置，已有连接保持不变。", "New connections will use these settings. Existing connections stay open."), "success");
    }
    applyResult(saved);
    setSavedAt(new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" }));
  };
  const disableUnavailableRules = useCallback(async () => {
    setCheckingOutbounds(true);
    try {
      const snapshot = await appServices.routing.snapshot();
      setOutbounds(snapshot.outbounds ?? []);
      const available = new Set((snapshot.outbounds ?? []).map((item) => item.id));
      const targets = rulesRef.current.filter((rule) => !rule.disabled && proxyRoute(rule.outbound).base.startsWith("nic_") && !available.has(proxyRoute(rule.outbound).base));
      // Use the normal validation and save queue so edits in flight cannot restore an old state.
      targets.forEach((rule) => updateRule(rule.id, { disabled: true }));
      notify(text("出口检查完成", "Egress check complete"), targets.length
        ? text(`已禁用 ${targets.length} 条失效出口规则，校验完成后自动保存。可随时重新启用。`, `Disabled ${targets.length} unavailable-egress rules; changes save after validation. You can enable them again.`)
        : text("没有需要禁用的失效出口规则。", "No unavailable-egress rules need disabling."));
    } catch (error) {
      notify(text("出口检查失败", "Egress check failed"), error instanceof Error ? error.message : String(error), "error");
    } finally {
      setCheckingOutbounds(false);
    }
  }, [notify, text, updateRule]);

  const counts = useMemo(() => ({
    process: rules.filter((rule) => rule.match_type === "process").length,
    domain: rules.filter((rule) => rule.match_type === "domain").length,
    ip: rules.filter((rule) => rule.match_type === "ip").length,
  }), [rules]);

  const overBatchLimit = batchValueCount > ROUTING_BATCH_MAX_VALUES;
  // Keep focus on the primary action throughout validation and conflict resolution.
  const batchCount = batchPreview ? batchPreview.add_count + (replaceBatchConflicts ? batchPreview.conflict_count : 0) : 0;
  const cannotSubmitBatch = saving || batchApplying || (batchPreview
    ? batchPreview.invalid_count > 0 || batchCount === 0
    : batchChecking || !batchValueCount || overBatchLimit);
  return (
    <main ref={page} className={`routing-page${ruleView === "sets" ? " routing-page-sets" : ""}`}>
      <PageHeader
        title={text("分流规则", "Routing")} titleRef={heading} titleFocusable
        leading={onBack && <IconAction label={text("返回云端网关", "Back to Cloud Gateway")} onPress={onBack}><ArrowLeft size={18} /></IconAction>}
        segments={<Tabs
          className="page-tabs"
          selectedKey={ruleView}
          onSelectionChange={key => setRuleView(key as "manual" | "sets" | "proxies")}>
          <Tabs.ListContainer>
            <Tabs.List aria-label={text("规则管理", "Rule management")}>
            <Tabs.Tab id="manual">{text("手动规则", "Manual rules")}<Tabs.Indicator /></Tabs.Tab>
            <Tabs.Tab id="proxies">{text("代理服务器", "Proxy servers")}<Tabs.Indicator /></Tabs.Tab>
            <Tabs.Tab id="sets">{text("规则集订阅", "Rule set subscriptions")}<Tabs.Indicator /></Tabs.Tab>
          </Tabs.List>
          </Tabs.ListContainer>
        </Tabs>}
        description={t("routing_hint")}
        actions={ruleView === "manual" && <div className="routing-save-state">
          <Button
            className="routing-reload"
            aria-label={text("重新载入", "Reload")}
            isDisabled={saving || loading}
            onPress={() => {
            if (pendingSave) setReloadOpen(true); else void load();
          }}
            variant="ghost"
            size="sm"
            isIconOnly><RefreshCw size={17} /></Button>
          <span key={saving ? "saving" : pendingSave ? "pending" : savedAt ? "saved" : "loading"} className="motion-inline-swap">{saving
            ? text("正在保存…", "Saving…")
            : pendingSave
              ? text("有未保存更改", "Unsaved changes")
            : savedAt
              ? text(`已保存 ${savedAt}`, `Saved ${savedAt}`)
              : import.meta.env.DEV && !isDesktopRuntime() && !loading ? text("预览 · 示例数据", "Preview · Sample data")
              : loading ? text("正在读取…", "Loading…") : text("未加载", "Not loaded")}</span>
          {(pendingSave || saving) && <Button isDisabled={saving || !pendingSave || revisionMissing} onPress={() => void saveRules(true)} size="sm">{saving ? <Spinner aria-hidden="true" size="sm" /> : <Save size={17} />}
            {text("保存更改", "Save changes")}
          </Button>}
        </div>}
      />

      <div className="routing-notice-slot">
        {revisionMissing && ruleView === "manual" ? (
          <Notice intent="warning">{versionNotice}</Notice>
        ) : restartRequirement.required && restartRequirement.reason === "proxy_changed" ? (
          <Notice intent="warning">{text("代理配置已更改。请启动或重启 TUN 以应用规则。", "Proxy settings changed. Start or restart TUN to apply the rules.")}</Notice>
        ) : restartRequirement.required && restartRequirement.reason === "remote_exit" ? (
          <Notice intent="warning">{pendingSave || saving
            ? text("请先保存更改，再重启 TUN 以应用网关规则。", "Save your changes, then restart TUN to apply the gateway rules.")
            : remoteRestartMessage(text)}</Notice>
        ) : engineRuntime.mode !== "tun" ? (
          <Notice intent="info">
            {text(
              "分流规则仅由 TUN 模式加载；当前系统代理流量不会根据这些规则切换出口或拒绝连接。",
              "Routing rules are loaded only in TUN mode; current system-proxy traffic is not routed or blocked by these rules.",
            )}
          </Notice>
        ) : restartRequirement.required && restartRequirement.reason === "dns_server_changed" ? (
          <Notice intent={tunRunning ? "warning" : "info"}>{tunRunning
            ? text("规则 DNS 服务器已保存，重启 TUN 后生效。", "Rule DNS servers saved. Restart TUN to apply the changes.")
            : text("规则 DNS 服务器已保存，下次启动 TUN 时生效。", "Rule DNS servers saved. The changes apply next time TUN starts.")}</Notice>
        ) : restartRequirement.required && restartRequirement.reason === "external_ruleset_changed" ? (
          <Notice intent={tunRunning ? "warning" : "info"}>{tunRunning
            ? text("规则集订阅已保存，重启 TUN 后生效。", "Rule set subscriptions saved. Restart TUN to apply the changes.")
            : text("规则集订阅已保存，下次启动 TUN 时生效。", "Rule set subscriptions saved. The changes apply next time TUN starts.")}</Notice>
        ) : tunRunning ? (
          <Notice intent={restartRequirement.required ? "warning" : "info"}>
            {restartRequirement.required
              ? restartRequirement.reason === "enable_fakeip"
                ? text(
                    "规则已保存，但域名分流所需的 DNS 配置尚未启用；请重启聚合以完整生效。",
                    "Rules are saved, but the DNS configuration required for domain routing is not active; restart aggregation for full effect.",
                  )
                : text(
                    "规则已保存，但当前 TUN 配置无法完整加载这项更改；请重启聚合。",
                    "Rules are saved, but the current TUN configuration cannot load this change completely; restart aggregation.",
                  )
              : text(
                  "TUN 会监听规则文件。加载更改后，新连接使用新规则，已有连接保持原路径。",
                  "TUN watches the rule files. New connections use the changes after loading. Existing connections keep their paths.",
                )}
          </Notice>
        ) : !pendingSave && rules.some(rule => !rule.disabled && !rule.error && proxyRoute(rule.outbound).proxy) ? (
          <Notice intent="info">{text("代理规则将在下次启动 TUN 时生效。", "Proxy rules apply the next time TUN starts.")}</Notice>
        ) : !pendingSave && !rules.some(targetMismatch) && rules.some(rule => !rule.disabled && !rule.error && isRemoteExit(rule.outbound)) ? (
          <Notice intent="info">{text("网关规则已保存，将在下次启动 TUN 时生效。",
            "Gateway rules saved. They will take effect the next time TUN starts.")}</Notice>
        ) : null}
      </div>

      {ruleView === "manual" ? <>
      <Panel className="routing-workspace">
        <div className="routing-type-bar">
          <Tabs
            selectedKey={activeType}
            onSelectionChange={key => {
              setActiveType(key as MatchType);
              if (key !== activeType && isRemoteExit(newOutbound) && !dynamicTarget(pinned?.address)) setNewExit({ id: "aggregation" });
              setSelected(new Set());
            }}>
            <Tabs.ListContainer>
              <Tabs.List aria-label={text("匹配类型", "Rule type")}>
                {(Object.keys(matchLabels) as MatchType[]).map((type) => (
                  <Tabs.Tab key={type} id={type} aria-label={`${matchLabels[type]} · ${counts[type]}`}>{typeIcons[type]}
                    {typeName(type)} <span className="routing-type-count">{counts[type]}</span>
                  <Tabs.Indicator /></Tabs.Tab>
                ))}
              </Tabs.List>
            </Tabs.ListContainer>
          </Tabs>
          <div className="routing-actions">
            <SearchField className="hm-search"
              aria-label={text("筛选当前类型规则", "Filter current rules")}
              value={filter}
              onChange={input => setFilter(input)}>
              <SearchField.Group>
                <SearchField.SearchIcon />
                <SearchField.Input
                  ref={filterRef}
                  aria-keyshortcuts="Control+f"
                  autoComplete="off"
                  spellCheck={false}
                  placeholder={text("搜索规则", "Search rules")} />
                <SearchField.ClearButton aria-label={text("清除筛选", "Clear filter")} />
              </SearchField.Group>
            </SearchField>
            {selected.size > 0 && <Button
              className="routing-delete motion-inline-swap"
              aria-label={text(`删除选中 (${selected.size})`, `Delete selected (${selected.size})`)}
              onPress={() => setDeleteOpen(true)}
              variant="ghost"
              size="sm"><Trash2 size={17} />{selected.size}</Button>}
            <Dropdown>
              <Button aria-label={text("更多规则操作", "More rule actions")} variant="ghost" size="sm" isIconOnly><Ellipsis size={17} /></Button>
              <Dropdown.Popover placement="bottom end">
                <Dropdown.Menu aria-label={text("更多规则操作", "More rule actions")}>
                  <Dropdown.Item id="batch" textValue={text("批量添加", "Batch add")} onAction={openBatch}>
                    <PanelsTopLeft size={17} /><Label>{text("批量添加", "Batch add")}</Label>
                  </Dropdown.Item>
                  <Dropdown.Item id="disable" textValue={text("禁用失效出口的规则", "Disable unavailable rules")}
                    isDisabled={loading || checkingOutbounds} onAction={() => void disableUnavailableRules()}>
                    <RefreshCw size={17} /><Label>{text(checkingOutbounds ? "正在检查出口…" : "禁用失效出口的规则",
                      checkingOutbounds ? "Checking egress…" : "Disable unavailable rules")}</Label>
                  </Dropdown.Item>
                  <Separator />
                  <Dropdown.Item id="import" textValue={text("导入备份", "Import backup")} onAction={() => void importRules()}>
                    <ArrowDown size={17} /><Label>{text("导入备份", "Import backup")}</Label>
                  </Dropdown.Item>
                  <Dropdown.Item id="export" textValue={text("导出 / 分享", "Export / Share")} onAction={() => void appServices.routing.exportRules(
                    rules.map(serializeRule), orderRef.current.split(","),
                  ).then(path => path && notify(text("导出完成", "Export complete"), path, "success")).catch(error =>
                    notify(text("导出失败", "Export failed"), error instanceof Error ? error.message : String(error), "error"))}>
                    <ArrowUp size={17} /><Label>{text("导出 / 分享", "Export / Share")}</Label>
                  </Dropdown.Item>
                </Dropdown.Menu>
              </Dropdown.Popover>
            </Dropdown>
            <Tooltip delay={390} closeDelay={0}>
              <Button
                ref={composeButtonRef}
                className="routing-compose"
                aria-expanded={composing}
                aria-controls="rule-composer"
                aria-keyshortcuts="Control+n"
                aria-label={composing ? text("收起新建规则", "Close rule editor") : text("新建规则", "New rule")}
                onPress={() => setComposing(!composing)}
                variant={composing ? "secondary" : "primary"}
                size="sm">
                <Plus size={17} />
                <span>{composing ? text("收起编辑", "Close editor") : text("新建规则", "New rule")}</span>
              </Button>
              <Tooltip.Content>{composing ? text("收起编辑", "Close editor") : text("新建规则", "New rule")}</Tooltip.Content>
            </Tooltip>
          </div>
        </div>
        <div id="rule-composer" className="routing-composer" aria-hidden={!composing}
          onKeyDown={(event) => {
            if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || event.defaultPrevented) return;
            event.stopPropagation();
            setComposing(false);
            composeButtonRef.current?.focus();
          }}>
          {composing && <div className={`routing-add-row${proxies.length ? " with-proxies" : ""}${activeType !== "ip" ? " with-dns" : ""}`}>
            <div className="hm-input-row">{typeIcons[activeType]}<Input
              aria-label={text("新规则匹配值", "New rule match value")}
              spellCheck={false}
              autoComplete="off"
              ref={addRuleInputRef}
              value={composerValue}
              readOnly={lockIP}
              placeholder={activeType === "ip" && pinned?.address === "dual"
                ? text("IPv4、IPv6 地址或 CIDR 网段", "IPv4, IPv6 address or CIDR") : placeholders[activeType]}
              onChange={event => setNewValue(event.target.value)}
              onKeyDown={(event) => {
                if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
                if (event.key === "Enter" && composerValue.trim()) {
                  event.preventDefault();
                  void addRule();
                }
              }} /></div>
            {activeType === "process" && (
              <Button
                className="routing-process-button"
                aria-label={t("routing_select_process")}
                isDisabled={staleSelection}
                onPress={() => setProcessOpen(true)}
                variant="secondary"
                size="sm"><PanelsTopLeft size={17} /><span>{t("routing_select_process")}</span></Button>
            )}
            {activeType !== "ip" && <Input
              className="routing-add-dns"
              aria-label={text("新规则 DNS 服务器", "New rule DNS server")}
              spellCheck={false}
              autoComplete="off"
              value={newDNSServer}
              placeholder={text("DNS 服务器（可选）", "DNS server (optional)")}
              onChange={event => setNewDNSServer(event.target.value)} />}
            {activeType !== "ip" && <Choice
              className="routing-add-dns-type"
              label={text("新规则 DNS 查询类型", "New rule DNS query type")}
              value={newDNSQueryType}
              items={[
                { id: "both", label: text("A + AAAA", "A + AAAA") },
                { id: "A", label: "A" },
                { id: "AAAA", label: "AAAA" },
              ]}
              onChange={setNewDNSQueryType} />}
            <div className="routing-exit-group">
              <Choice className="routing-new-exit" label={text("新规则出口", "New rule egress")} value={staleSelection ? "" : newRoute.base}
                selectedText={pinned && !newOutbound.startsWith("remote_gw_") ? newOutbound : undefined}
                icon={pinned ? <EgressIcon outbound={newOutbound} /> : undefined}
                items={newRoute.proxy ? proxyEgress : manualOptions}
                onChange={id => setNewExit({ id: proxyOutbound(id, newRoute.proxy), target: targets.get(id)?.address })}
                descriptionId={isRemoteExit(newOutbound) ? "routing-multipath-hint" : undefined}
                placeholder={text("请重选出口", "Reselect exit")} />
              {proxies.length > 0 && <Choice label={text("新规则代理服务器", "New rule proxy server")} items={proxyOptions}
                disabled={!allowsProxy(newRoute.base)} value={newRoute.proxy || "none"}
                onChange={id => setNewExit({ id: proxyOutbound(newRoute.base, id) })} />}
            </div>
            <Button isDisabled={staleSelection || !composerValue.trim()} onPress={() => void addRule()} size="sm">
              {t("routing_add")}
            </Button>
          </div>}
        </div>

        {(activeType === "ip" || targets.size > 0 || staleSelection || activeRules.some(rule => isRemoteExit(rule.outbound))) &&
        <div className="routing-multipath" data-warning={composing && staleSelection}>
          <Cloud size={16} aria-hidden="true" />
          <span id="routing-multipath-hint" aria-live="polite">
            {composing && staleSelection
              ? text("配对目标已变更或不可用，请重选出口并确认目标。", "The paired target changed or is unavailable. Reselect the exit and check its target.")
              : !pinned && Array.from(targets.values()).some(target => target.address === "dual")
                ? text("选择双栈网关作为出口，让匹配的应用、域名或 IPv4、IPv6 网段使用这台服务器。",
                  "Choose a dual-stack gateway for the matching app, domain, IPv4 or IPv6 range.")
              : !pinned && Array.from(targets.values()).some(target => target.address === "public")
                ? text("新建规则时选择「云端网关 · 公网」，让匹配的应用、域名或 IPv4 地址使用网关。", "Choose Cloud Gateway · Public to route an app, domain or IPv4 range through your gateway.")
              : targets.size ? multipathHint(activeType, pinned, text)
                : text("先在云端网关添加服务器，验证并保存线路后，就可以在这里选择网关出口。",
                  "Add a server in Cloud Gateway, then verify and save the paths to make its exit available here.")}
          </span>
          {onOpenGateway && <Button variant="ghost" size="sm" onPress={event => onBack ? onBack() : onOpenGateway(event.target)}>
            {text("云端网关", "Cloud Gateway")}<ArrowUpRight size={14} aria-hidden="true" />
          </Button>}
        </div>}
        <div className="routing-grid-surface">
          {loading ? (
            <div key="routing-loading" className="routing-empty motion-state-content"><span className="hm-loading" role="status"><Spinner aria-hidden="true" size="sm" />{text("正在读取规则", "Loading rules")}</span></div>
          ) : activeRules.length === 0 ? (
            <div key={`routing-empty-${activeType}-${filter ? "filtered" : "plain"}`} className="routing-empty motion-state-content">
              {filter ? <Search size={17} /> : typeIcons[activeType]}
              <strong>{filter
                ? text("没有符合条件的规则", "No matching rules")
                : text(`还没有${matchLabels[activeType]}`, `No ${matchLabels[activeType].toLowerCase()} yet`)}</strong>
              {filter
                ? <Button onPress={() => { setFilter(""); filterRef.current?.focus(); }} variant="secondary" size="sm">{text("清除筛选", "Clear filter")}</Button>
                : <>
                  <span>{activeType === "process" ? text("为指定应用选择网络出口。", "Choose how an application connects.")
                    : activeType === "domain" ? text("让指定域名使用单独的出口。", "Route traffic for a domain through a specific egress.")
                    : text("为 IP 地址或网段指定出口。", "Choose an egress for an IP address or subnet.")}</span>
                  {!composing && <Button onPress={showComposer} size="sm"><Plus size={17} />
                    {text("添加第一条规则", "Add first rule")}
                  </Button>}
                </>}
            </div>
          ) : (
            <RuleTable activeRules={activeRules} proxies={proxyOptions} proxyEgress={proxyEgress} options={manualOptions} targets={targets} outboundLabel={outboundLabel}
              showDNS={activeType !== "ip"} selected={selected} setSelected={setSelected} updateRule={updateRule} draftError={draftError} />
          )}
        </div>
      </Panel>

      <footer className="routing-footer">
        <div className="routing-order-control">
          <span id="routing-order-label">{text("匹配顺序", "Match order")}</span>
          <Choice label={text("匹配顺序", "Match order")} descriptionId="routing-order-hint"
            value={matchOrder} disabled={loading || saving || batchApplying}
            items={matchOrders.map(id => ({ id, label: id.split(",").map(typeName).join(" → ") }))}
            onChange={order => {
              orderRef.current = order;
              setMatchOrder(order);
              applyRules(rulesRef.current.map(rule => ({ ...rule, priority: 2 - order.split(",").indexOf(rule.match_type) })), true);
              // Save a discrete selection before the user can navigate away.
              void saveRules(true);
            }} />
          <span id="routing-order-hint">{text("从左到右优先", "Leftmost first")}</span>
        </div>
        <span>{text(`显示 ${activeRules.length} 条 · 共 ${rules.length} 条`, `${activeRules.length} shown · ${rules.length} total`)}</span>
      </footer>
      </> : ruleView === "proxies" ? (
        <ProxyServers servers={proxies} rules={rules} revision={backendRevision.current} save={saveProxy}
          disabled={loading || saving || pendingSave || batchApplying || revisionMissing} />
      ) : <RuleSetsPanel preview={import.meta.env.DEV && !isDesktopRuntime()}
        active={pageActive}
        deferred={restartRequirement.required && restartRequirement.reason !== "external_ruleset_changed"}
        running={tunRunning}
        matchOrder={matchOrder.split(",").map(typeName)}
        outboundLabel={fullOutboundLabel}
        onChanged={() => refreshCatalog(true)} outbounds={egressOptions} />}

      <ConfirmAction isOpen={reloadOpen} title={text("放弃未保存的编辑？", "Discard unsaved edits?")}
        cancelLabel={t("routing_dialog_cancel")} confirmLabel={text("重新载入", "Reload")}
        onCancel={() => setReloadOpen(false)} onConfirm={() => { setReloadOpen(false); void load(); }}>
        {text("重新载入将用已保存的规则替换当前编辑。", "Reloading replaces your edits with the saved rules.")}
      </ConfirmAction>

      <ConfirmAction isOpen={deleteOpen} title={text("删除选中的规则？", "Delete selected rules?")}
        cancelLabel={t("routing_dialog_cancel")} confirmLabel={text("确认删除", "Delete")}
        onCancel={() => setDeleteOpen(false)} disabled={selected.size === 0}
        onConfirm={() => {
          selected.forEach((id) => {
            const timer = validationTimers.current.get(String(id));
            if (timer !== undefined) window.clearTimeout(timer);
            validationTimers.current.delete(String(id));
          });
          applyRules(rulesRef.current.filter((rule) => !selected.has(rule.id)).map((rule) => ({ ...rule, dirty: true })), true);
          setSelected(new Set());
          setDeleteOpen(false);
        }}>
        {text(
          `将删除 ${selected.size} 条规则。保存后不能从当前列表恢复。`,
          `${selected.size} ${selected.size === 1 ? "rule" : "rules"} will be deleted. This cannot be undone after saving.`,
        )}
      </ConfirmAction>

      <DialogBackdrop isOpen={processOpen} onOpenChange={setProcessOpen}>
        <Modal.Container size="lg" placement="center">
          <ProcessPicker initialValue={newValue} onCancel={() => setProcessOpen(false)} onConfirm={name => {
            setProcessOpen(false);
            setNewValue(name);
            void addRule(name, "process");
          }} />
        </Modal.Container>
      </DialogBackdrop>

      <DialogBackdrop isOpen={batchOpen} onOpenChange={open => !open && closeBatch()}>
        <Modal.Container size="lg" placement="center">
          <Modal.Dialog className="routing-batch-dialog">

            <Modal.Header><Modal.Heading className="routing-batch-title">{text("批量添加分流规则", "Batch add routing rules")}</Modal.Heading></Modal.Header>
            <Modal.Body>
              <div className="routing-batch-controls">
                <Choice label={text("规则类型", "Rule type")} caption={text("规则类型", "Rule type")} value={batchType}
                  disabled={batchApplying}
                  items={(Object.keys(matchLabels) as MatchType[]).map(id => ({ id, label: matchLabels[id] }))}
                  onChange={id => {
                    setBatchType(id as MatchType);
                    invalidateBatch();
                  }} />
                <Choice label={text("出口策略", "Egress policy")} caption={text("出口策略", "Egress policy")}
                  disabled={batchApplying} value={batchRoute.base} items={batchRoute.proxy ? proxyEgress : egressOptions}
                  onChange={id => { setBatchOutbound(proxyOutbound(id, batchRoute.proxy)); invalidateBatch(); }} />
                {proxies.length > 0 && <Choice className="routing-batch-proxy" label={text("代理服务器", "Proxy server")} caption={text("代理服务器", "Proxy server")}
                  disabled={batchApplying || !allowsProxy(batchRoute.base)} value={batchRoute.proxy || "none"} items={proxyOptions}
                  onChange={id => { setBatchOutbound(proxyOutbound(batchRoute.base, id)); invalidateBatch(); }} />}
              </div>
              <TextField className="routing-batch-editor" isDisabled={batchApplying} isInvalid={overBatchLimit}
                validationBehavior="aria" value={batchText} onChange={value => { setBatchText(value); invalidateBatch(); }}>
                <div className="routing-batch-editor-heading">
                  <Label>{text("匹配值", "Match values")}</Label>
                  <small className={overBatchLimit ? "is-over-limit" : ""}>{text(
                    `已识别 ${batchValueCount} 项`,
                    `${batchValueCount} ${batchValueCount === 1 ? "value" : "values"}`,
                  )}</small>
                </div>
                <TextArea autoFocus spellCheck={false}
                  placeholder={batchType === "domain"
                    ? "example.com\ncdn.example.com"
                    : batchType === "ip"
                      ? "192.0.2.10\n198.51.100.0/24"
                      : "browser.exe\ngame.exe"} />
                <Description className="routing-batch-helper">{batchType === "process"
                  ? text("每行一个进程名，也可用 Tab 分隔。名称中的空格和标点会保留。", "Use a new line or tab for each process. Spaces and punctuation in names are preserved.")
                  : text("每行输入一项，也可用逗号、分号、空格或 Tab 分隔。", "Separate entries with line breaks, commas, semicolons, spaces or tabs.")}</Description>
                <FieldError>{text(`每次最多 ${ROUTING_BATCH_MAX_VALUES} 项，请拆分后再预览。`, `Split the list into batches of up to ${ROUTING_BATCH_MAX_VALUES} values.`)}</FieldError>
              </TextField>
              {batchPreview && (
                <div className="routing-batch-preview">
                  <div className="routing-batch-summary" role="status">
                    <Chip color="success" variant="soft" size="sm">{text(`新增 ${batchPreview.add_count}`, `${batchPreview.add_count} new`)}</Chip>
                    <Chip color="default" variant="soft" size="sm">{text(`重复 ${batchPreview.duplicate_count}`, `${batchPreview.duplicate_count} duplicates`)}</Chip>
                    <Chip color="warning" variant="soft" size="sm">{text(`冲突 ${batchPreview.conflict_count}`, `${batchPreview.conflict_count} conflicts`)}</Chip>
                    <Chip color={batchPreview.invalid_count > 0 ? "danger" : "default"} variant="soft" size="sm">{text(`无效 ${batchPreview.invalid_count}`, `${batchPreview.invalid_count} invalid`)}</Chip>
                  </div>
                  {batchPreview.conflict_count > 0 && (
                    <Checkbox isDisabled={batchApplying} isSelected={replaceBatchConflicts} onChange={checked => setReplaceBatchConflicts(checked)}>
                      <Checkbox.Content>
                        <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                        <Label>{text("将冲突规则更新为本次选择的出口", "Update conflicting rules to the selected egress")}</Label>
                      </Checkbox.Content>
                    </Checkbox>
                  )}
                  {batchPreview.invalid_count > 0 && (
                    <Notice intent="error">
                      {text("请修正无效项后重新检查，当前不会保存任何更改。", "Fix invalid values and check again; no changes will be saved yet.")}
                    </Notice>
                  )}
                  {(batchPreview.items ?? []).some((item) => item.status === "invalid" || item.status === "conflict") && (
                    <div className="routing-batch-issues">
                      {(batchPreview.items ?? [])
                        .filter((item) => item.status === "invalid" || item.status === "conflict")
                        .slice(0, 40)
                        .map((item, index) => (
                          <div key={`${item.status}-${item.input}-${index}`} className={`routing-batch-issue is-${item.status}`}>
                            <strong>{item.input}</strong>
                            <span>{item.status === "conflict"
                              ? text(`当前出口：${fullOutboundLabel(item.existing_outbound || "")}`, `Current egress: ${fullOutboundLabel(item.existing_outbound || "")}`)
                              : item.message}</span>
                          </div>
                        ))}
                    </div>
                  )}
                </div>
              )}
            </Modal.Body>
            <Modal.Footer className="routing-batch-actions">
              <Button isDisabled={batchApplying} onPress={closeBatch} variant="secondary" size="sm">{t("routing_dialog_cancel")}</Button>
              {batchPreview ? (
                <Button
                  aria-disabled={cannotSubmitBatch} isPending={batchApplying}
                  onPress={cannotSubmitBatch ? undefined : () => void confirmBatch()}
                  size="sm">{batchApplying ? <Spinner aria-hidden="true" size="sm" /> : <Plus size={17} />}{text(
                    `添加 ${batchCount} 条规则`,
                    batchCount === 1 ? "Add 1 rule" : `Add ${batchCount} rules`,
                  )}</Button>
              ) : (
                <Button
                  aria-disabled={cannotSubmitBatch} isPending={batchChecking}
                  onPress={cannotSubmitBatch ? undefined : () => void previewBatch()}
                  size="sm">{batchChecking ? <Spinner aria-hidden="true" size="sm" /> : <CircleCheck size={15} />}{text(batchValueCount > 0 ? `预览 ${batchValueCount} 条` : "检查并预览", batchValueCount > 0 ? `Preview ${batchValueCount}` : "Check and preview")}</Button>
              )}
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>

      <ConfirmAction isOpen={importPreviewOpen} title={text("替换当前分流规则？", "Replace current routing rules?")}
        cancelLabel={t("routing_dialog_cancel")} confirmLabel={text("确认导入", "Import and replace")}
        pending={saving} disabled={revisionMissing} error={importError}
        onCancel={() => setImportPreviewOpen(false)} onConfirm={() => void confirmImport()}>
        {text(
          `文件已通过校验。导入后，当前的 ${rules.length} 条规则将全部替换为文件中的 ${importPreview?.rules?.length ?? 0} 条规则。`,
          `The file passed validation. Importing it will replace all current rules (${rules.length}) with those in the file (${importPreview?.rules?.length ?? 0}).`,
        )}
      </ConfirmAction>
    </main>
  );
}
