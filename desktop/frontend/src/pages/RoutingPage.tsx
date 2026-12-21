import { Panel, DialogBackdrop, ConfirmationBackdrop } from "../components/ui/Surfaces";
import { RuleTable, type DraftRule } from "./routing/RuleTable";
import { useListShortcuts } from "../components/shell/useListShortcuts";
import { usePageActive } from "../components/shell/PageActivity";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AlertDialog, Button, Checkbox, Chip, Dropdown, Input, Label, Modal, SearchField, Separator, Spinner, Tabs, TextArea } from "@heroui/react";
import { Notice } from "../components/ui/Notice";
import { Choice } from "../components/ui/Choice";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { AppWindow, ArrowDown, ArrowUp, CircleCheck, Ellipsis, Globe, PanelsTopLeft, Plug, Plus, RefreshCw, Save, Search, Trash2 } from "lucide-react";
import { appServices, type RoutingBatchPreview, type RoutingDraft, type RoutingRule, type RoutingSnapshot, type RunningProcess } from "../platform/services";
import { RuleSetsPanel } from "../components/RuleSetsPanel";
import { PageHeader } from "../components/shell/PageHeader";
import { useI18n } from "../i18n/i18n";
import { isDesktopRuntime } from "../platform/runtime";
import { LatestSaveQueue } from "../platform/latestSaveQueue";
import {
  parseRoutingBatchValues,
  ROUTING_BATCH_MAX_VALUES,
  routingRuleIdentity,
} from "./routingBatch";
import { routingFeedback } from "./routingEffect";

type MatchType = "process" | "domain" | "ip";
const typeIcons = { process: <AppWindow size={17} />, domain: <Globe size={17} />, ip: <Plug size={17} /> };
const matchOrders = ["process,domain,ip", "process,ip,domain", "domain,process,ip", "domain,ip,process", "ip,process,domain", "ip,domain,process"];
const normalizeOrder = (order?: string[] | null) => matchOrders.includes(order?.join(",") ?? "") ? order!.join(",") : matchOrders[0];

const newID = () => globalThis.crypto?.randomUUID?.() ?? `rule-${Date.now()}-${Math.random()}`;

export const makeDrafts = (rules: RoutingRule[]): DraftRule[] =>
  rules.map((rule) => ({ ...rule, id: newID() }));

const serializeRule = ({ match_type, value, outbound, disabled, priority }: RoutingRule): RoutingRule => ({
  match_type, value, outbound, ...(disabled ? { disabled } : {}), ...(priority ? { priority } : {}),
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

const browserProcessFixture = (): RunningProcess[] | null => {
  if (!import.meta.env.DEV || isDesktopRuntime()) return null;
  return [
    "ApplicationFrameHost.exe",
    "ChatGPT.exe",
    "cmd.exe",
    "codex.exe",
    "conhost.exe",
    "explorer.exe",
    "steam.exe",
    "WindowsTerminal.exe",
  ].map((name) => ({ name }));
};

export function RoutingPage() {
  const [ruleView, setRuleView] = useState<"manual" | "sets">("manual");
  const pageActive = usePageActive();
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
  const [activeType, setActiveType] = useState<MatchType>("process");
  const [filter, setFilter] = useState("");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [newValue, setNewValue] = useState("");
  const [newOutbound, setNewOutbound] = useState("aggregation");
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [checkingOutbounds, setCheckingOutbounds] = useState(false);
  const [savedAt, setSavedAt] = useState("");
  const [pendingSave, setPendingSave] = useState(false);
  const [engineRuntime, setEngineRuntime] = useState({ phase: "stopped", mode: "tun" });
  const [restartRequirement, setRestartRequirement] = useState({ required: false, reason: "" });
  const [reloadOpen, setReloadOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [processOpen, setProcessOpen] = useState(false);
  const [processes, setProcesses] = useState<RunningProcess[]>([]);
  const [processSearch, setProcessSearch] = useState("");
  const [processLoading, setProcessLoading] = useState(false);
  const [importPreview, setImportPreview] = useState<RoutingDraft | null>(null);
  const [importPreviewOpen, setImportPreviewOpen] = useState(false);
  const [batchOpen, setBatchOpen] = useState(false);
  const [batchType, setBatchType] = useState<MatchType>("domain");
  const [batchOutbound, setBatchOutbound] = useState("aggregation");
  const [batchText, setBatchText] = useState("");
  const [batchPreview, setBatchPreview] = useState<RoutingBatchPreview | null>(null);
  const batchRequest = useRef(0);
  const [batchChecking, setBatchChecking] = useState(false);
  const [batchApplying, setBatchApplying] = useState(false);
  const [replaceBatchConflicts, setReplaceBatchConflicts] = useState(false);
  const batchValueCount = useMemo(() => parseRoutingBatchValues(batchText, batchType).length, [batchText, batchType]);
  const loaded = useRef(false);
  const loadRequest = useRef(0);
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
    setRestartRequirement({
      required: snapshot.restart_required,
      reason: snapshot.restart_reason ?? "",
    });
    return routingFeedback(snapshot, engineRuntime.phase, engineRuntime.mode, text);
  }, [engineRuntime.mode, engineRuntime.phase, text]);

  const load = useCallback(async (quiet = false) => {
    const request = ++loadRequest.current;
    const revision = editRevision.current;
    if (!quiet) setLoading(true);
    const engineTask = appServices.engine.snapshot()
      .then((engine) => {
        if (request === loadRequest.current) setEngineRuntime({ phase: engine.phase, mode: engine.mode });
      })
      .catch(() => undefined);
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
      orderRef.current = normalizeOrder(snapshot.match_order);
      setMatchOrder(orderRef.current);
      const available = new Set((snapshot.outbounds ?? []).map((outbound) => outbound.id));
      const nextRules = reconcileSavedDrafts(snapshot.rules ?? [], rulesRef.current).map((rule) => rule.disabled || available.has(rule.outbound)
        ? rule
        : {
            ...rule,
            error: text(
              `出口 ${rule.outbound.replace(/^nic_/, "")} 未启用或当前不可用`,
              `Outbound ${rule.outbound.replace(/^nic_/, "")} is disabled or unavailable`,
            ),
          });
      rulesRef.current = nextRules;
      setRules(nextRules);
      setOutbounds(snapshot.outbounds ?? []);
      setRestartRequirement({ required: snapshot.restart_required, reason: snapshot.restart_reason ?? "" });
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
    void engineTask;
  }, [clearValidation, notify, text]);

  const localEdits = useRef(false);
  localEdits.current = pendingSave || saving;
  useEffect(() => {
    if (pageActive && !localEdits.current) void load(loaded.current);
  }, [load, pageActive]);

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
      const result = await appServices.routing.validate(draft, currentRules);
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
    const invalid = submitted.find((rule) => rule.validating || rule.error || !rule.value.trim());
    if (invalid) {
      if (showToast) notify(
        text("尚未保存", "Not saved"),
        invalid.error || text("请等待规则校验完成", "Please wait for rule validation to finish"),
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
  }, [applyResult, applyRules, notify, text]);

  useEffect(() => {
    if (!loaded.current || !backendRevision.current || !pendingSave || reloadOpen || loading || importPreviewOpen || batchOpen ||
        rules.some((rule) => rule.validating || rule.error)) {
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
  }, [pendingSave, rules, saveRules, reloadOpen, loading, importPreviewOpen, batchOpen]);

  const addRule = useCallback(async (value = newValue, type: MatchType = activeType) => {
    if (addRulePending.current) return;
    addRulePending.current = true;
    try {
      const candidate: DraftRule = {
        id: newID(),
        match_type: type,
        value,
        outbound: newOutbound,
        validating: true,
        dirty: true,
      };
      const result = await appServices.routing.validate(
        candidate,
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
      setNewValue((current) => current === value ? "" : current);
    } catch (error) {
      notify(text("添加规则失败", "Unable to add rule"), String(error), "error");
    } finally {
      addRulePending.current = false;
    }
  }, [activeType, applyRules, newOutbound, newValue, notify, text]);

  const openProcesses = useCallback(async () => {
    setProcessOpen(true);
    setProcessLoading(true);
    setProcessSearch("");
    try {
      setProcesses((await appServices.routing.listProcessChoices()) ?? []);
    } catch (error) {
      const fixture = browserProcessFixture();
      if (fixture) {
        setProcesses(fixture);
      } else {
        notify(text("无法读取进程", "Unable to list processes"), error instanceof Error ? error.message : String(error), "error");
        setProcesses([]);
      }
    } finally {
      setProcessLoading(false);
    }
  }, [notify, text]);

  const importRules = useCallback(async () => {
    try {
      const preview = await appServices.routing.importRules();
      if (!preview) return;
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
        notify(text("导入失败", "Import failed"), error instanceof Error ? error.message : String(error), "error");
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
    setBatchOutbound(newOutbound);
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
    const invalidDraft = rulesRef.current.find((rule) => rule.validating || rule.error || !rule.value.trim());
    if (invalidDraft) {
      notify(
        text("暂时不能批量保存", "Cannot save the batch yet"),
        invalidDraft.error || text("请先完成当前列表中的规则校验。", "Finish validating the current rules first."),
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
  }, [applyResult, applyRules, batchPreview, batchType, notify, replaceBatchConflicts, text]);

  const activeRules = useMemo(() => rules.filter((rule) => {
    if (rule.match_type !== activeType) return false;
    const keyword = filter.trim().toLowerCase();
    return !keyword || rule.value.toLowerCase().includes(keyword) ||
      (outbounds ?? []).find((outbound) => outbound.id === rule.outbound)?.label.toLowerCase().includes(keyword);
  }), [activeType, filter, outbounds, rules]);

  // Filtering, a background refresh or editing a match can hide a selected row.
  // Destructive actions must only target what the user can still see.
  useEffect(() => {
    setSelected((previous) => {
      if (previous.size === 0) return previous;
      const remaining = activeRules.filter((rule) => previous.has(rule.id)).map((rule) => rule.id);
      return remaining.length === previous.size ? previous : new Set<string>(remaining);
    });
  }, [activeRules]);

  const outboundLabel = useCallback((id: string) => {
    if (id === "aggregation") return t("routing_outbound_aggregation");
    if (id === "direct") return t("routing_outbound_direct");
    if (id === "reject") return t("routing_outbound_reject");
    return (outbounds ?? []).find((outbound) => outbound.id === id)?.label ?? id.replace(/^nic_/, "");
  }, [outbounds, t]);

  const egressOptions = useMemo(() => (outbounds ?? []).map(({ id }) => ({ id, label: outboundLabel(id) })), [outboundLabel, outbounds]);
  const disableUnavailableRules = useCallback(async () => {
    setCheckingOutbounds(true);
    try {
      const snapshot = await appServices.routing.snapshot();
      setOutbounds(snapshot.outbounds ?? []);
      const available = new Set((snapshot.outbounds ?? []).map((item) => item.id));
      const targets = rulesRef.current.filter((rule) => !rule.disabled && rule.outbound.startsWith("nic_") && !available.has(rule.outbound));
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

  const filteredProcesses = useMemo(() => {
    const keyword = processSearch.trim().toLowerCase();
    return processes.filter((process) => !keyword || process.name.toLowerCase().includes(keyword));
  }, [processSearch, processes]);

  // Keep focus on the primary action throughout validation and conflict resolution.
  const batchCount = batchPreview ? batchPreview.add_count + (replaceBatchConflicts ? batchPreview.conflict_count : 0) : 0;
  const cannotSubmitBatch = saving || batchApplying || (batchPreview
    ? batchPreview.invalid_count > 0 || batchCount === 0
    : batchChecking || !batchText.trim());
  return (
    <main className={`routing-page${ruleView === "sets" ? " routing-page-sets" : ""}`}>
      <PageHeader
        title={text("分流规则", "Routing")}
        segments={<Tabs
          className="page-tabs"
          selectedKey={ruleView}
          onSelectionChange={key => setRuleView(key as "manual" | "sets")}>
          <Tabs.ListContainer>
            <Tabs.List aria-label={text("规则管理", "Rule management")}>
            <Tabs.Tab id="manual">{text("手动规则", "Manual rules")}<Tabs.Indicator /></Tabs.Tab>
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
        ) : engineRuntime.mode !== "tun" ? (
          <Notice intent="info">
            {text(
              "分流规则仅由 TUN 模式加载；当前系统代理流量不会根据这些规则切换出口或拒绝连接。",
              "Routing rules are loaded only in TUN mode; current system-proxy traffic is not routed or blocked by these rules.",
            )}
          </Notice>
        ) : (engineRuntime.phase === "running" || engineRuntime.phase === "degraded") ? (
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
        ) : null}
      </div>

      {ruleView === "manual" ? <>
      <Panel className="routing-workspace">
        <div className="routing-type-bar">
          <Tabs
            selectedKey={activeType}
            onSelectionChange={key => {
            setActiveType(key as MatchType);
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
            <Button
              ref={composeButtonRef}
              className="routing-compose"
              aria-expanded={composing}
              aria-controls="rule-composer"
              aria-keyshortcuts="Control+n"
              aria-label={composing ? text("收起新建规则", "Close rule editor") : text("新建规则", "New rule")}
              onPress={() => setComposing(!composing)}
              variant={composing ? "secondary" : "primary"}
              size="sm"><Plus size={17} />
              <span>{composing ? text("收起编辑", "Close editor") : text("新建规则", "New rule")}</span>
            </Button>
          </div>
        </div>
        <div id="rule-composer" className="routing-composer" aria-hidden={!composing}
          onKeyDown={(event) => {
            if (event.key !== "Escape" || event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || event.defaultPrevented) return;
            event.stopPropagation();
            setComposing(false);
            composeButtonRef.current?.focus();
          }}>
          {composing && <div className="routing-add-row">
            <div className="hm-input-row">{typeIcons[activeType]}<Input
              aria-label={text("新规则匹配值", "New rule match value")}
              spellCheck={false}
              autoComplete="off"
              ref={addRuleInputRef}
              value={newValue}
              placeholder={placeholders[activeType]}
              onChange={event => setNewValue(event.target.value)}
              onKeyDown={(event) => {
                if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
                if (event.key === "Enter" && newValue.trim()) {
                  event.preventDefault();
                  void addRule();
                }
              }} /></div>
            {activeType === "process" && (
              <Button
                className="routing-process-button"
                aria-label={t("routing_select_process")}
                onPress={() => void openProcesses()}
                variant="secondary"
                size="sm"><PanelsTopLeft size={17} /><span>{t("routing_select_process")}</span></Button>
            )}
            <Choice label={text("新规则出口", "New rule egress")} value={newOutbound}
              items={egressOptions} onChange={setNewOutbound} />
            <Button isDisabled={!newValue.trim()} onPress={() => void addRule()} size="sm">
              {t("routing_add")}
            </Button>
          </div>}
        </div>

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
                ? <Button onPress={() => setFilter("")} variant="ghost" size="sm">{text("清除筛选", "Clear filter")}</Button>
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
            <RuleTable activeRules={activeRules} outbounds={outbounds} outboundLabel={outboundLabel}
              selected={selected} setSelected={setSelected} updateRule={updateRule} />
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
      </> : <RuleSetsPanel preview={import.meta.env.DEV && !isDesktopRuntime()} onChanged={() => {
        void appServices.routing.snapshot().then((snapshot) => {
          setRestartRequirement({ required: snapshot.restart_required, reason: snapshot.restart_reason ?? "" });
        }).catch((error) => notify(text("无法刷新生效状态", "Unable to refresh apply status"), String(error), "warning"));
      }} outbounds={egressOptions} />}

      <ConfirmationBackdrop isOpen={reloadOpen} onOpenChange={setReloadOpen}>
        <AlertDialog.Container>
          <AlertDialog.Dialog>
            <AlertDialog.Header>
              <AlertDialog.Icon status="warning" />
              <AlertDialog.Heading>{text("放弃未保存的编辑？", "Discard unsaved edits?")}</AlertDialog.Heading>
            </AlertDialog.Header>
            <AlertDialog.Body>{text("重新载入将用已保存的规则替换当前编辑。", "Reloading replaces your edits with the saved rules.")}</AlertDialog.Body>
            <AlertDialog.Footer>
              <Button size="sm" variant="secondary" onPress={() => setReloadOpen(false)}>{t("routing_dialog_cancel")}</Button>
              <Button size="sm" variant="danger" onPress={() => { setReloadOpen(false); void load(); }}>{text("重新载入", "Reload")}</Button>
            </AlertDialog.Footer>
          </AlertDialog.Dialog>
        </AlertDialog.Container>
      </ConfirmationBackdrop>

      <DialogBackdrop isOpen={deleteOpen} onOpenChange={open => setDeleteOpen(open)}>
        <Modal.Container size="md" placement="center">
          <Modal.Dialog>

            <Modal.Header><Modal.Heading>{text("删除选中的规则？", "Delete selected rules?")}</Modal.Heading></Modal.Header>
            <Modal.Body>{text(
              `将删除 ${selected.size} 条规则。保存后不能从当前列表恢复。`,
              `${selected.size} rules will be deleted and cannot be restored from this list after saving.`,
            )}</Modal.Body>
            <Modal.Footer>
              <Button onPress={() => setDeleteOpen(false)} variant="secondary" size="sm">{t("routing_dialog_cancel")}</Button>
              <Button
                onPress={() => {
                selected.forEach((id) => {
                  const timer = validationTimers.current.get(String(id));
                  if (timer !== undefined) window.clearTimeout(timer);
                  validationTimers.current.delete(String(id));
                });
                applyRules(rulesRef.current.filter((rule) => !selected.has(rule.id)).map((rule) => ({ ...rule, dirty: true })), true);
                setSelected(new Set());
                setDeleteOpen(false);
              }}
                size="sm">{text("确认删除", "Delete")}</Button>
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>

      <DialogBackdrop isOpen={processOpen} onOpenChange={open => setProcessOpen(open)}>
        <Modal.Container size="lg" placement="center">
          <Modal.Dialog className="process-dialog">

            <Modal.Header><Modal.Heading>{t("routing_process_dialog_title")}</Modal.Heading></Modal.Header>
            <Modal.Body>
              <SearchField className="hm-search"
                aria-label={text("搜索运行中进程", "Search running processes")}
                autoFocus
                value={processSearch}
                onChange={input => setProcessSearch(input)}>
                <SearchField.Group>
                  <SearchField.SearchIcon />
                  <SearchField.Input placeholder={t("routing_process_search_placeholder")} />
                  <SearchField.ClearButton />
                </SearchField.Group>
              </SearchField>
              <div className="process-list">
                {processLoading ? <span className="hm-loading" role="status"><Spinner aria-hidden="true" size="sm" />{t("routing_process_loading")}</span> : filteredProcesses.length === 0
                  ? <span>{t("routing_process_empty")}</span>
                  : filteredProcesses.map((process) => (
                    <Button variant="ghost" key={process.name} onClick={event => {
                      setNewValue(process.name);
                      if (event.detail !== 2) return;
                      setActiveType("process");
                      setProcessOpen(false);
                      void addRule(process.name, "process");
                    }} className={newValue === process.name ? "is-selected" : ""}>
                      <span className="process-icon" aria-hidden="true">
                        {process.icon
                          ? <img src={process.icon} alt="" />
                          : <AppWindow size={17} />}
                      </span>
                      <span className="process-name">{process.name}</span>
                    </Button>
                  ))}
              </div>
            </Modal.Body>
            <Modal.Footer>
              <Button onPress={() => setProcessOpen(false)} variant="secondary" size="sm">{t("routing_dialog_cancel")}</Button>
              <Button
                isDisabled={!newValue}
                onPress={() => {
                setActiveType("process");
                setProcessOpen(false);
                void addRule(newValue, "process");
              }}
                size="sm">{text("添加进程规则", "Add process rule")}</Button>
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>

      <DialogBackdrop isOpen={batchOpen} onOpenChange={open => !open && closeBatch()}>
        <Modal.Container size="lg" placement="center">
          <Modal.Dialog className="routing-batch-dialog">

            <Modal.Header><Modal.Heading className="routing-batch-title">{text("批量添加分流规则", "Batch add routing rules")}</Modal.Heading></Modal.Header>
            <Modal.Body>
              <div className="routing-batch-intro">
                <span>{batchType === "process"
                  ? text("每行输入一个进程名，名称中的空格与标点会完整保留。", "Enter one process per line; spaces and punctuation are preserved.")
                  : text("每行输入一项，也支持逗号、分号或空格分隔。", "Enter one value per line, or separate values with commas, semicolons, or spaces.")}</span>
              </div>
              <div className="routing-batch-controls">
                <Choice label={text("规则类型", "Rule type")} caption={text("规则类型", "Rule type")} value={batchType}
                  disabled={batchApplying}
                  items={(Object.keys(matchLabels) as MatchType[]).map(id => ({ id, label: matchLabels[id] }))}
                  onChange={id => {
                    setBatchType(id as MatchType);
                    invalidateBatch();
                  }} />
                <Choice label={text("出口策略", "Egress policy")} caption={text("出口策略", "Egress policy")}
                  disabled={batchApplying} value={batchOutbound} items={egressOptions}
                  onChange={id => { setBatchOutbound(id); invalidateBatch(); }} />
              </div>
              <label className="routing-batch-editor">
                <span className="routing-batch-editor-heading">
                  <span>{text("匹配值", "Match values")}</span>
                  <small className={batchValueCount > ROUTING_BATCH_MAX_VALUES ? "is-over-limit" : ""}>{text(
                    `已识别 ${batchValueCount} 项`,
                    `${batchValueCount} ${batchValueCount === 1 ? "value" : "values"}`,
                  )}</small>
                </span>
                <TextArea
                  autoFocus
                  disabled={batchApplying}
                  value={batchText}
                  placeholder={batchType === "domain"
                    ? "example.com\ncdn.example.com"
                    : batchType === "ip"
                      ? "192.0.2.10\n198.51.100.0/24"
                      : "browser.exe\ngame.exe"}
                  onChange={event => {
                    setBatchText(event.target.value);
                    invalidateBatch();
                  }} />
                <small className="routing-batch-helper">{batchType === "process"
                  ? text("进程名中的空格和标点会保留；请使用换行或 Tab 分隔。", "Spaces and punctuation in process names are preserved; use line breaks or tabs as separators.")
                  : text("域名和 IP 也可使用空格或 Tab 分隔；单次最多 2000 条。", "Domains and IPs may also be separated by spaces or tabs; up to 2,000 values per batch.")}</small>
              </label>
              {batchPreview && (
                <div className="routing-batch-preview">
                  <div className="routing-batch-summary">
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
                              ? text(`当前出口：${outboundLabel(item.existing_outbound || "")}`, `Current egress: ${outboundLabel(item.existing_outbound || "")}`)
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
                  aria-disabled={cannotSubmitBatch}
                  onPress={cannotSubmitBatch ? undefined : () => void confirmBatch()}
                  size="sm">{batchApplying ? <Spinner aria-hidden="true" size="sm" /> : <Plus size={17} />}{text(
                    `添加 ${batchCount} 条规则`,
                    batchCount === 1 ? "Add 1 rule" : `Add ${batchCount} rules`,
                  )}</Button>
              ) : (
                <Button
                  aria-disabled={cannotSubmitBatch}
                  onPress={cannotSubmitBatch ? undefined : () => void previewBatch()}
                  size="sm">{batchChecking ? <Spinner aria-hidden="true" size="sm" /> : <CircleCheck size={15} />}{text(batchValueCount > 0 ? `预览 ${batchValueCount} 条` : "检查并预览", batchValueCount > 0 ? `Preview ${batchValueCount}` : "Check and preview")}</Button>
              )}
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>

      <DialogBackdrop isOpen={importPreviewOpen} onOpenChange={open => !open && !saving && setImportPreviewOpen(false)}>
        <Modal.Container size="md" placement="center">
          <Modal.Dialog>

            <Modal.Header><Modal.Heading>{text("替换当前分流规则？", "Replace current routing rules?")}</Modal.Heading></Modal.Header>
            <Modal.Body>
              {text(
                `文件已通过格式、版本和全部规则校验。确认后将用 ${importPreview?.rules?.length ?? 0} 条规则原子替换当前 ${rules.length} 条规则。`,
                `The file passed format, version, and rule validation. Confirm to atomically replace the current ${rules.length} rules with ${importPreview?.rules?.length ?? 0} imported rules.`,
              )}
            </Modal.Body>
            <Modal.Footer>
              <Button isDisabled={saving} onPress={() => setImportPreviewOpen(false)} variant="secondary" size="sm">{t("routing_dialog_cancel")}</Button>
              <Button isDisabled={saving} onPress={() => void confirmImport()} size="sm">{text("确认导入", "Import and replace")}</Button>
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>
    </main>
  );
}
