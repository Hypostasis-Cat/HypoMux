import { RuleSetEditor, emptyDraft, type DraftRuleSet } from "./RuleSetEditor";
import { RuleSetLookupPanel } from "./RuleSetLookupPanel";
import { ConfirmAction } from "./ui/ConfirmAction";
import { Button, Checkbox, Chip, Pagination, SearchField, Spinner, Table } from "@heroui/react";
import { Notice } from "./ui/Notice";
import { NoticeTransition } from "./ui/NoticeTransition";
import { Choice } from "./ui/Choice";
import { ChevronDown, ChevronRight, Pencil, RotateCw, Trash2 } from "lucide-react";
import { useCallback, useEffect, useEffectEvent, useId, useRef, useState } from "react";
import { appServices, type RuleSet, type RuleSetEntries, type RuleSetSnapshot } from "../platform/services";
import { useI18n } from "../i18n/i18n";
import { ServiceMessage } from "./ui/ServiceMessage";

export type RuleSetOutboundOption = { id: string; label: string };

type Mutation =
  | { kind: "add" | "edit" }
  | { kind: "update" | "toggle"; set: RuleSet }
  | { kind: "rebind"; rows: RuleSet[]; outbound: string; inline?: boolean }
  | { kind: "remove" | "enable" | "disable" | "refresh"; rows: RuleSet[] };

const sample: RuleSetSnapshot = {
  revision: "preview",
  sets: [{ id: "preview-steam", name: "Steam", url: "https://rules.example.com/steam.yaml", outbound: "direct", entry_count: 3, format: "clash-provider" }],
};

function isSnapshot(value: RuleSetSnapshot | null): value is RuleSetSnapshot {
  return typeof value?.revision === "string" && value.revision.length > 0 && Array.isArray(value.sets);
}

const editDraft = (set: RuleSet): DraftRuleSet => ({
  name: set.name, url: set.url, outbound: set.outbound, priority: String(set.priority ?? 0),
  manualFirst: !!set.manual_first, interval: String(set.interval_hours ?? 0),
});

// Carry across only fields the user actually edited. A stale name change must
// never silently restore an older URL or exit from the original snapshot.
function mergeDraft(draft: DraftRuleSet, original: RuleSet, current: RuleSet) {
  const before = editDraft(original);
  const next = editDraft(current);
  const keep = <K extends keyof DraftRuleSet>(key: K) => {
    if (draft[key] !== before[key]) next[key] = draft[key];
  };
  (Object.keys(next) as (keyof DraftRuleSet)[]).forEach(keep);
  return next;
}

const formatTime = (seconds: number | undefined, locale: string) => {
  if (!seconds) return "";
  try {
    return new Date(seconds * 1000).toLocaleString(locale === "en" ? "en-US" : "zh-CN");
  } catch {
    return "";
  }
};

// RuleSetsPanel manages the subscribed domain-category lists (issue #62): each
// list is one row bound to a single outbound, so a whole category can be routed
// without typing its domains one by one.
export function RuleSetsPanel({
  outbounds,
  preview = false,
  active: pageActive = true,
  matchOrder,
  running = false,
  deferred = false,
  outboundLabel,
  onChanged,
}: {
  preview?: boolean;
  active?: boolean;
  running?: boolean;
  deferred?: boolean;
  matchOrder?: string[];
  outboundLabel?: (id: string) => string;
  onChanged?: () => void;
  outbounds: RuleSetOutboundOption[];
}) {
  const { t, locale } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const [selectedID, setSelectedID] = useState("");
  const contentID = useId();
  const contentPanel = useRef<HTMLElement>(null);
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(0);
  const [content, setContent] = useState<RuleSetEntries | null>(null);
  const [contentError, setContentError] = useState("");
  const [contentLoading, setContentLoading] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<RuleSet[] | null>(null);
  const [editing, setEditing] = useState<RuleSet | undefined>();
  const [checked, setChecked] = useState<string[]>([]);
  const [batchOutbound, setBatchOutbound] = useState("direct");
  const [progress, setProgress] = useState("");
  const stopQueue = useRef(false);
  const [stopping, setStopping] = useState(false);
  const [deleteError, setDeleteError] = useState("");
  const [snapshot, setSnapshot] = useState<RuleSetSnapshot | null>(null);
  const sets = snapshot?.sets ?? [];
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [pending, setPending] = useState<Mutation | null>(null);
  const exitToRefocus = useRef<HTMLButtonElement | null>(null);
  const writing = useRef(false);
  const generation = useRef(0);
  const [draft, setDraft] = useState(emptyDraft);
  const [notice, setNotice] = useState<{ intent: "success" | "error"; message: string; rowID?: string } | null>(null);
  const noticeRow = notice?.rowID && sets.some(row => row.id === notice.rowID) ? notice.rowID : undefined;
  const invalidResponse = text("规则集版本缺失，请重新读取或重启后台。", "Missing rule set revision. Reload or restart the agent.");
  const locked = preview || loading || !snapshot || pending !== null;
  const active = (kind: Mutation["kind"], id: string) =>
    pending && "set" in pending && pending.kind === kind && pending.set.id === id;
  const labelFor = outboundLabel ?? ((id: string) => outbounds.find(item => item.id === id)?.label ?? id.replace(/^nic_/, ""));
  const unavailable = (set: RuleSet) => outbounds.length > 0 && !outbounds.some(item => item.id === set.outbound);
  const problem = (set: RuleSet) => !!snapshot?.cache_issues?.[set.id] || unavailable(set);
  const broken = sets.filter(set => !set.disabled && problem(set));
  const repairs = sets.filter(set => snapshot?.cache_issues?.[set.id]);
  const chosen = sets.filter(set => checked.includes(set.id));
  const canRebind = (rows: RuleSet[], outbound: string) => !editing && outbounds.some(item => item.id === outbound)
    && rows.some(row => row.outbound !== outbound);
  const resetEditor = () => { setEditing(undefined); setDraft(emptyDraft); };
  const startEdit = (set: RuleSet) => {
    setEditing(set);
    setDraft(editDraft(set));
  };
  const awaitingRepairs = broken.some(row => snapshot?.cache_issues?.[row.id]);
  const needsRestart = (set: RuleSet) => running && (deferred || snapshot?.pending_restart?.includes(set.id));
  const status = (set: RuleSet) => {
    if (set.disabled) return t("rulesets_disabled");
    if (snapshot?.cache_issues?.[set.id]) return text("需要修复", "Needs repair");
    if (unavailable(set)) return text("出口离线", "Exit offline");
    if (set.pending_download || !set.entry_count) return text("待下载", "Pending download");
    if (needsRestart(set)) return text("待重启 TUN", "Restart TUN");
    if (set.last_error) return text("沿用旧缓存", "Cached version");
    if (awaitingRepairs) return text("待修复后应用", "Awaiting repairs");
    return running ? text("已发布", "Published") : text("已下载", "Downloaded");
  };

  const load = useCallback(async (background = false) => {
    const request = ++generation.current;
    if (!background) setLoading(true);
    setLoadError("");
    try {
      const next = preview ? sample : await appServices.ruleSets.list();
      if (!isSnapshot(next)) throw new Error(invalidResponse);
      if (request !== generation.current) return;
      setSnapshot(next);
      return next;
    } catch (reason) {
      if (request !== generation.current) return;
      setSnapshot(null);
      setLoadError(String(reason) || invalidResponse);
    } finally {
      if (request === generation.current) setLoading(false);
    }
  }, [preview, invalidResponse]);

  useEffect(() => {
    void load();
    return () => { generation.current++; };
  }, [load]);

  // Disabling the trigger during a save prevents the popover from returning
  // focus. Restore it only if the user hasn't moved on to another control.
  useEffect(() => {
    if (pending || !exitToRefocus.current) return;
    const trigger = exitToRefocus.current;
    exitToRefocus.current = null;
    if (pageActive && !document.hidden && trigger.isConnected && document.activeElement === document.body) {
      trigger.focus({ preventScroll: true });
    }
  }, [pending, pageActive]);

  // After an explicit reload keep the local changes, including when a stale
  // row was removed elsewhere. Saving again always requires a new click.
  useEffect(() => {
    if (!editing || !snapshot || pending) return;
    const current = snapshot.sets.find(row => row.id === editing.id);
    if (editing === current || (current && JSON.stringify(editDraft(editing)) === JSON.stringify(editDraft(current)))) return;
    setEditing(current);
    if (current) setDraft(draft => mergeDraft(draft, editing, current));
    setNotice({ intent: "error", message: current
      ? text("订阅已在其他位置更改。已保留你修改的字段，请核对后重新保存。", "This subscription changed elsewhere. Review your edits before saving again.")
      : text("订阅已在其他位置删除。草稿已保留，可重新添加。", "This subscription was removed elsewhere. You can add it again from the draft.") });
  }, [editing, snapshot, pending, locale]);

  const reportBackgroundChange = useEffectEvent(() => onChanged?.());
  const lastRunning = useRef<boolean | undefined>(running);
  // Background checks update status without advancing the edit revision.
  useEffect(() => {
    if (!pageActive) {
      // TUN can restart while the user is away from the routing page.
      lastRunning.current = undefined;
      return;
    }
    if (preview || !snapshot || locked || deleteTarget || editing) return;
    let cancelled = false;
    const refresh = async () => {
      if (document.hidden || writing.current) return;
      const request = ++generation.current;
      try {
        const next = await appServices.ruleSets.list();
        if (cancelled || request !== generation.current || !isSnapshot(next)) return;
        if (JSON.stringify(next) === JSON.stringify(snapshot)) return;
        if (next.revision !== snapshot.revision) {
          setChecked([]);
          setNotice(null);
        }
        setSnapshot(next);
        reportBackgroundChange();
      } catch { /* A background read must not discard an edit. */ }
    };
    if (lastRunning.current !== running) {
      const returning = lastRunning.current === undefined;
      lastRunning.current = running;
      if (returning || running) void refresh();
    }
    const timer = sets.some(set => !set.disabled && set.interval_hours) ? window.setInterval(refresh, 60000) : undefined;
    window.addEventListener("focus", refresh);
    return () => { cancelled = true; window.clearInterval(timer); window.removeEventListener("focus", refresh); };
  }, [preview, pageActive, snapshot, locked, editing, deleteTarget, running]);

  const selected = sets.find((set) => set.id === selectedID);
  useEffect(() => {
    if (selectedID) contentPanel.current?.scrollIntoView?.({ block: "nearest" });
  }, [selectedID]);
  // An exit or schedule edit leaves the downloaded entries and current page intact.
  const sourceID = selected?.id;
  const sourceIssue = sourceID && snapshot?.cache_issues?.[sourceID];
  useEffect(() => {
    if (!sourceID) { setContent(null); return; }
    let cancelled = false;
    setContent(null);
    setContentError("");
    setContentLoading(true);
    const timer = window.setTimeout(() => {
      const example = ["steampowered.com", "steamcommunity.com", "steamcontent.com"].filter((value) => value.includes(query.toLowerCase().trim()));
      const request = preview
        ? Promise.resolve({ entries: example.map((value) => ({ kind: "domain_suffix", value })), total: example.length, downloaded: true })
        : appServices.ruleSets.entries(sourceID, query, page * 100, 100);
      request.then((result) => { if (!cancelled) setContent(result); })
        .catch((reason) => { if (!cancelled) setContentError(String(reason)); })
        .finally(() => { if (!cancelled) setContentLoading(false); });
    }, 180);
    return () => { cancelled = true; window.clearTimeout(timer); };
  }, [sourceID, selected?.url, selected?.content_sha256, selected?.updated_at, selected?.pending_download, sourceIssue, query, page, preview]);
  const chooseSet = (id: string) => { setSelectedID(current => current === id ? "" : id); setQuery(""); setPage(0); };
  const kindLabel = (kind: string) => ({ domain: text("完整域名", "Domain"), domain_suffix: text("域名后缀", "Domain suffix"), domain_keyword: text("域名关键词", "Domain keyword"), domain_regex: text("域名正则", "Domain regex"), ip_cidr: "IP / CIDR" }[kind] ?? kind);

  const mutate = async (action: Mutation) => {
    if (locked || writing.current || !snapshot) return;
    if (action.kind === "rebind" && !canRebind(action.rows, action.outbound)) return;
    const rowID = action.kind === "rebind" && action.inline ? action.rows[0].id : undefined;
    writing.current = true;
    const request = ++generation.current;
    const revision = snapshot.revision;
    setPending(action);
    setNotice(null);
    setDeleteError("");
    let downloaded = false;
    let committed = false;
    let message = t("rulesets_save_success");
    try {
      let saved = snapshot;
      if (action.kind === "refresh") {
        stopQueue.current = false;
        setStopping(false);
        const failed: string[] = [];
        let completed = 0;
        for (const row of action.rows) {
          if (request !== generation.current || stopQueue.current) break;
          setProgress(`${completed + 1} / ${action.rows.length} · ${row.name}`);
          try {
            saved = await appServices.ruleSets.update(row.id, revision);
            if (!isSnapshot(saved)) throw new Error(invalidResponse);
          } catch (error) {
            failed.push(row.name + " · " + String(error));
            saved = await appServices.ruleSets.list();
            if (!isSnapshot(saved)) throw new Error(invalidResponse);
          }
          if (request !== generation.current) return;
          setSnapshot(saved);
          completed++;
          if (saved.revision !== revision) throw new Error(text("订阅已在其他位置修改，已停止后续更新。", "Subscriptions changed elsewhere. Queue stopped."));
        }
        if (request !== generation.current) return;
        message = text(`已检查 ${completed} / ${action.rows.length} 个订阅`, `Checked ${completed} of ${action.rows.length} subscriptions`);
        if (failed.length > 0) {
          setNotice({ intent: "error", message: message + " · " + failed.join(" · ") });
          onChanged?.();
          return;
        }
      } else if (action.kind === "update") {
        saved = await appServices.ruleSets.update(action.set.id, revision);
        if (!isSnapshot(saved)) throw new Error(invalidResponse);
        const updated = saved.sets.find(row => row.id === action.set.id);
        message = updated?.content_sha256 && updated.content_sha256 === action.set.content_sha256 && !snapshot.cache_issues?.[action.set.id]
          ? text("已检查，内容没有变化。", "Checked. Content unchanged.") : t("rulesets_update_success");
      } else {
        const row = {
          id: editing?.id ?? "", name: draft.name.trim(), url: draft.url.trim(),
          outbound: draft.outbound, priority: Number(draft.priority),
          manual_first: draft.manualFirst, interval_hours: Number(draft.interval),
        };
        const affected = new Set("rows" in action ? action.rows.map(item => item.id) : []);
        let next: RuleSet[];
        switch (action.kind) {
          case "add": next = [...sets, row]; break;
          case "edit": next = sets.map(item => item.id === editing?.id ? { ...item, ...row } : item); break;
          case "toggle": next = sets.map(item => item.id === action.set.id ? { ...item, disabled: !item.disabled } : item); break;
          case "remove": next = sets.filter(item => !affected.has(item.id)); break;
          case "enable": case "disable":
            next = sets.map(item => affected.has(item.id) ? { ...item, disabled: action.kind === "disable" } : item); break;
          case "rebind":
            next = sets.map(item => affected.has(item.id) ? { ...item, outbound: action.outbound } : item);
            message = text("出口已保存。", "Exit saved.");
            break;
        }
        saved = await appServices.ruleSets.save(next, revision);
        if (!isSnapshot(saved)) throw new Error(invalidResponse);
        committed = true;
        if (request !== generation.current) return;
        setSnapshot(saved);
        if (!rowID) setChecked([]);
        if (action.kind === "remove") {
          setDeleteTarget(null);
          if (affected.has(selectedID)) chooseSet(selectedID);
        }
        if (action.kind === "add" || action.kind === "edit") {
          const fetch = !editing || editing.url !== row.url;
          const target = editing?.id ?? saved.sets.find(item => !sets.some(old => old.id === item.id))?.id;
          setEditing(undefined);
          setDraft(current => current === draft ? emptyDraft : current);
          if (fetch && target) {
            downloaded = true;
            saved = await appServices.ruleSets.update(target, saved.revision);
            message = text("已保存并下载规则集。", "Saved and downloaded the rule set.");
          }
        }
      }
      if (request !== generation.current) return;
      if (!isSnapshot(saved)) throw new Error(invalidResponse);
      setSnapshot(saved);
      if (action.kind === "update") {
        setSelectedID(action.set.id);
        setQuery("");
        setPage(0);
      }
      setNotice({ intent: "success", message, rowID });
    } catch (reason) {
      if (request !== generation.current) return;
      const current = await load(!!rowID);
      if (current?.revision !== revision) setChecked([]);
      if (action.kind === "remove" && current?.revision === revision) {
        setDeleteError(String(reason));
      } else {
        setDeleteTarget(null);
        const label = action.kind === "update" || action.kind === "refresh" ? "rulesets_update_failed" : "rulesets_save_failed";
        setNotice({ intent: "error", rowID, message: downloaded
          ? text("订阅已保存，下载失败。可点击「立即更新」重试。", "Subscription saved. Download failed. Choose Update now to retry. ") + String(reason)
          : t(label).replace("{error}", String(reason)) });
      }
      if (committed || current?.revision !== revision) onChanged?.();
      return;
    } finally {
      writing.current = false;
      setPending(null);
      setProgress("");
    }
    onChanged?.();
  };

  const exitPicker = (set: RuleSet) => {
    const missing = !outbounds.some(item => item.id === set.outbound);
    const label = labelFor(set.outbound);
    const choices = missing ? [...outbounds, { id: set.outbound, label: text(`不可用 · ${label}`, `Unavailable · ${label}`), disabled: true }] : outbounds;
    const saving = pending?.kind === "rebind" && pending.rows.some(row => row.id === set.id && row.outbound !== pending.outbound);
    return <Choice className="ruleset-row-exit" label={text(`${set.name} 的出口`, `Exit for ${set.name}`)}
      triggerRef={saving && pending.inline ? trigger => { if (trigger) exitToRefocus.current = trigger; } : undefined}
      icon={saving ? <Spinner size="sm" aria-label={text("正在保存出口", "Saving exit")} /> : <span className="ruleset-exit-label" aria-hidden="true">{text("出口", "Exit")}</span>}
      value={set.outbound} items={choices} disabled={locked || !!editing || outbounds.length === 0}
      onChange={outbound => void mutate({ kind: "rebind", rows: [set], outbound, inline: true })} />;
  };

  const exitFeedback = (set: RuleSet) => {
    const pinned = snapshot?.pinned_outbounds?.[set.id];
    const showBinding = running && !set.disabled && pinned && pinned !== set.outbound;
    const local = noticeRow === set.id ? notice : null;
    return <NoticeTransition>
      {local?.intent === "error" && <Notice intent="error">
        <ServiceMessage message={local.message} fallback="Refresh the rules and verify that the selected exit is available." />
      </Notice>}
      {showBinding ? <Notice intent="warning">
        {unavailable(set)
          ? text(`当前 TUN 绑定「${labelFor(pinned)}」。请选择可用出口。`, `TUN is bound to ${labelFor(pinned)}. Choose an available exit.`)
          : text(`当前 TUN 绑定「${labelFor(pinned)}」，重启 TUN 后切换到「${labelFor(set.outbound)}」。`,
            `TUN is bound to ${labelFor(pinned)}. Restart TUN to switch to ${labelFor(set.outbound)}.`)}
      </Notice> : local?.intent === "success" && <Notice intent="success">
        {set.disabled ? text("出口已保存，订阅仍处于禁用状态。", "Exit saved. This subscription remains disabled.")
          : !running && !problem(set) && !set.pending_download && set.entry_count
            ? text("出口已保存，下次启动 TUN 时生效。", "Exit saved. It will apply next time TUN starts.")
            : local.message}
      </Notice>}
    </NoticeTransition>;
  };

  return (
    <div className="routing-rulesets-surface">
      <div className="routing-rulesets-heading">
        <h2>{text("订阅管理", "Subscription management")}</h2>
        <p>{t("rulesets_hint")}</p>
      </div>
      {preview && <Notice intent="info">{text("浏览器预览 · 以下为示例规则，未连接桌面服务。", "Browser preview · Sample rules only; desktop service is disconnected.")}</Notice>}
      <NoticeTransition>
        {notice && !noticeRow && (
          <Notice intent={notice.intent}>
            {notice.intent === "error"
              ? <ServiceMessage message={notice.message} fallback="Check the subscription URL and current rules before retrying." />
              : notice.message}
          </Notice>
        )}
      </NoticeTransition>
      <RuleSetEditor key={editing?.id ?? "new"} editing={editing} draft={draft} setDraft={setDraft} outbounds={outbounds}
        order={matchOrder ?? [text("进程", "Process"), text("域名", "Domain"), "IP"]} locked={locked}
        busy={pending?.kind === "add" || pending?.kind === "edit"} full={sets.length >= 16}
        cancel={resetEditor} save={() => void mutate({ kind: editing ? "edit" : "add" })} />
      <RuleSetLookupPanel snapshot={snapshot} outboundLabel={labelFor} disabled={locked} />
      <Notice visible={repairs.length > 0 || broken.length > 0} intent="warning">
        {text("部分订阅的缓存或出口不可用。请修复缓存、修改出口或停用失效的订阅。", "Some caches or exits are unavailable. Repair the caches, change exits or disable affected subscriptions.")}
        <div className="ruleset-tools">
          {repairs.length > 0 && <Button size="sm" variant="secondary" isDisabled={locked || !!editing} onPress={() => void mutate({ kind: "refresh", rows: repairs })}>{text("修复缓存", "Repair caches")}</Button>}
          {broken.length > 0 && <Button size="sm" variant="secondary" isDisabled={locked || !!editing} onPress={() => void mutate({ kind: "disable", rows: broken })}>{text("停用失效订阅", "Disable unavailable")}</Button>}
        </div>
      </Notice>
      <div className="ruleset-list-heading">
        <h3>{text("已添加的订阅", "Your subscriptions")}</h3>
        {!loading && !loadError && <span>{text(`${sets.length} 个订阅`, sets.length === 1 ? "1 subscription" : `${sets.length} subscriptions`)}</span>}
      </div>
      {!!sets.length && !loading && <div className="ruleset-tools">
        <Checkbox aria-label={text("全选订阅", "Select all subscriptions")} isDisabled={locked || !!editing}
          isSelected={chosen.length === sets.length} isIndeterminate={chosen.length > 0 && chosen.length < sets.length}
          onChange={all => setChecked(all ? sets.map(item => item.id) : [])}>
          <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
            <span>{chosen.length ? text(`已选 ${chosen.length} 项`, `${chosen.length} selected`) : text("全选", "Select all")}</span>
          </Checkbox.Content>
        </Checkbox>
        <Button size="sm" variant="secondary" isDisabled={locked || !!editing}
          onPress={() => void mutate({ kind: "refresh", rows: chosen.length ? chosen : sets })}>
          <RotateCw size={15} />{chosen.length ? text("更新所选", "Update selected") : text("全部更新", "Update all")}
        </Button>
        {!chosen.length && !preview && <span className="ruleset-exit-hint">{text("选择新出口后自动保存，无需重新下载。", "Changing an exit saves automatically without downloading again.")}</span>}
        {chosen.length > 0 && <>
          <Button size="sm" variant="secondary" isDisabled={locked || !chosen.some(item => item.disabled)} onPress={() => void mutate({ kind: "enable", rows: chosen })}>{text("批量启用", "Enable selected")}</Button>
          <Button size="sm" variant="secondary" isDisabled={locked || !chosen.some(item => !item.disabled)} onPress={() => void mutate({ kind: "disable", rows: chosen })}>{text("批量禁用", "Disable selected")}</Button>
          <Choice label={text("所选订阅的出口", "Exit for selection")} value={batchOutbound} items={outbounds} disabled={locked} onChange={setBatchOutbound} />
          <Button size="sm" variant="secondary" isDisabled={locked || !canRebind(chosen, batchOutbound)} onPress={() => void mutate({ kind: "rebind", rows: chosen, outbound: batchOutbound })}>{text("更换出口", "Change exit")}</Button>
          <Button size="sm" variant="ghost" isDisabled={locked} onPress={() => { setDeleteError(""); setDeleteTarget(chosen); }}>{text("批量删除", "Delete selected")}</Button>
        </>}
        {progress && <><span role="status">{progress}</span><Button size="sm" variant="ghost" isDisabled={stopping}
          onPress={() => { stopQueue.current = true; setStopping(true); }}>{stopping ? text("正在停止…", "Stopping…") : text("当前项结束后停止", "Stop after current")}</Button></>}
      </div>}
      {loading ? (
        <div className="routing-rulesets-empty">
          <span className="hm-loading" role="status"><Spinner aria-hidden="true" size="sm" />{t("rulesets_loading")}</span>
        </div>
      ) : loadError ? (
        <Notice intent="error">
          <ServiceMessage message={loadError} fallback="Could not load rule sets. Retry before making changes." />
          <Button onPress={() => void load()} variant="secondary" size="sm">{text("重新读取规则集", "Retry loading rule sets")}</Button>
        </Notice>
      ) : sets.length === 0 ? (
        <p className="routing-rulesets-empty">{t("rulesets_empty")}</p>
      ) : (
        <ul className="routing-rulesets-list">
          {sets.map((set) => (
            <li key={set.id} className={`routing-rulesets-row${set.disabled ? " is-disabled" : ""}`}>
              <div className="routing-rulesets-main">
                <div className="ruleset-title-line">
                  <div className="ruleset-identity">
                    <Checkbox aria-label={text("选择订阅 ", "Select subscription ") + set.name} isDisabled={locked || !!editing}
                      isSelected={checked.includes(set.id)} onChange={yes => setChecked(current => yes ? [...current, set.id] : current.filter(id => id !== set.id))}>
                      <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content>
                    </Checkbox>
                    <span className="routing-rulesets-name">{set.name}</span>
                  </div>
                  <Chip color={set.disabled || !set.entry_count ? "default" : problem(set) || needsRestart(set) || awaitingRepairs || set.last_error ? "warning" : "success"} variant="soft" size="sm">{status(set)}</Chip>
                  {exitPicker(set)}
                </div>
                {exitFeedback(set)}
                <span className="ruleset-source">{set.url}</span>
                <span className="routing-rulesets-meta">
                  {t("rulesets_priority").replace("{priority}", String(set.priority ?? 0))}
                  {set.entry_count !== undefined
                    ? ` · ${t("rulesets_entries").replace("{count}", String(set.entry_count)).replace("{format}", set.format ?? "")}${set.ignored_count ? ` · ${t("rulesets_ignored").replace("{count}", String(set.ignored_count))}` : ""}`
                    : ` · ${t("rulesets_never_fetched")}`}
                  {set.manual_first && text(" · 手动优先", " · Manual first")}
                  {set.interval_hours === 24 ? text(" · 每天", " · Daily") : set.interval_hours === 168 ? text(" · 每周", " · Weekly")
                    : set.interval_hours ? text(` · 每 ${set.interval_hours} 小时`, ` · Every ${set.interval_hours}h`) : ""}
                </span>
                <span className="routing-rulesets-meta">
                  {set.updated_at ? text("内容更新 ", "Changed ") + formatTime(set.updated_at, locale) : ""}
                  {set.last_error && set.last_success_at && set.last_success_at !== set.updated_at
                    ? " · " + text("上次成功 ", "Last success ") + formatTime(set.last_success_at, locale) : ""}
                  {set.checked_at && set.checked_at !== set.updated_at
                    ? (set.updated_at ? " · " : "") + text("最近检查 ", "Checked ") + formatTime(set.checked_at, locale) : ""}
                </span>
                <Notice visible={!!set.last_error} intent="error" copyable>{set.last_error}</Notice>
              </div>
              <div className="routing-rulesets-actions">
                <Button size="sm" variant="ghost" isDisabled={locked || !!editing}
                  onPress={() => { setChecked([]); startEdit(set); }}>
                  <Pencil size={15} />{text("编辑", "Edit")}
                </Button>
                <Button
                  size="sm"
                  aria-expanded={selected?.id === set.id}
                  aria-controls={selected?.id === set.id ? contentID : undefined}
                  onPress={() => chooseSet(set.id)}
                  variant="ghost">{selected?.id === set.id ? <ChevronDown size={15} /> : <ChevronRight size={15} />}{selected?.id === set.id ? text("收起内容", "Hide contents") : text("查看内容", "View contents")}</Button>
                <Button
                  size="sm"
                  isDisabled={locked || !!editing}
                  onPress={() => void mutate({ kind: "update", set })}
                  variant="secondary">{active("update", set.id) ? <Spinner aria-hidden="true" size="sm" /> : <RotateCw size={17} />}{t("rulesets_update_now")}</Button>
                <Button
                  size="sm"
                  isDisabled={locked || !!editing}
                  onPress={() => void mutate({ kind: "toggle", set })}
                  variant="secondary">{active("toggle", set.id) && <Spinner aria-hidden="true" size="sm" />}{set.disabled ? t("rulesets_enable") : t("rulesets_disable")}</Button>
                <Button
                  size="sm"
                  isDisabled={locked || !!editing}
                  onPress={() => { setDeleteError(""); setDeleteTarget([set]); }}
                  variant="ghost"><Trash2 size={15} />{t("rulesets_delete")}</Button>
              </div>
      {selected?.id === set.id && <section id={contentID} ref={contentPanel} className="ruleset-content" aria-label={text("规则集内容", "Rule set contents")}>
        <div className="ruleset-content-heading"><div><p>{text("已下载并解析的条目；实际出口还受手动规则和优先级影响。", "Downloaded entries; manual rules and priorities also affect routing.")}</p></div>
          <Chip color={selected.disabled ? "default" : "success"} variant="soft" size="sm">{status(selected)}</Chip>
        </div>
        <div className="ruleset-content-tools">
          <SearchField className="hm-search"
            aria-label={text("搜索规则集内容", "Search rule set contents")}
            value={query}
            onChange={input => { setQuery(input); setPage(0); }}>
            <SearchField.Group>
              <SearchField.SearchIcon />
              <SearchField.Input placeholder={text("搜索域名或 IP", "Search domains or IPs")} />
              <SearchField.ClearButton />
            </SearchField.Group>
          </SearchField>
          <span>{content ? text(`${content.total} 条匹配`, `${content.total} matches`) : ""}</span>
        </div>
        {contentLoading ? <span className="hm-loading" role="status"><Spinner aria-hidden="true" size="sm" />{text("正在读取规则内容", "Loading rule contents")}</span>
          : contentError ? <Notice intent="error">{contentError}</Notice>
          : !content?.downloaded ? <p className="ruleset-content-empty">{text("订阅地址已保存，尚无本地规则内容。点击「立即更新」下载后即可查看。", "Subscription saved, but no local rules are available. Choose Update now to download them.")}</p>
          : content.entries.length === 0 ? <p className="ruleset-content-empty">{text("没有匹配的规则。", "No matching rules.")}</p>
          : <Table className="ruleset-entry-table">
              <Table.ScrollContainer className="ruleset-entry-scroll">
                <Table.Content aria-label={text("已下载规则", "Downloaded rules")}>
                  <Table.Header>
                    <Table.Column>{text("匹配类型", "Match type")}</Table.Column>
                    <Table.Column isRowHeader>{text("匹配内容", "Match value")}</Table.Column>
                  </Table.Header>
                  <Table.Body>
                    {content.entries.map((entry, index) => (
                      <Table.Row key={index} id={index} textValue={entry.value}>
                        <Table.Cell>{kindLabel(entry.kind)}</Table.Cell>
                        <Table.Cell><code>{entry.value}</code></Table.Cell>
                      </Table.Row>
                    ))}
                  </Table.Body>
                </Table.Content>
              </Table.ScrollContainer>
            </Table>}
        {content && content.total > 100 && (
          <Pagination className="ruleset-pagination" aria-label={text("规则集内容分页", "Rule set pages")}>
            <Pagination.Content>
              <Pagination.Item>
                <Pagination.Previous isDisabled={page === 0 || contentLoading} onPress={() => setPage(page - 1)}>
                  <Pagination.PreviousIcon />{text("上一页", "Previous")}
                </Pagination.Previous>
              </Pagination.Item>
              <Pagination.Item>
                <Pagination.Summary aria-live="polite">{page + 1} / {Math.ceil(content.total / 100)}</Pagination.Summary>
              </Pagination.Item>
              <Pagination.Item>
                <Pagination.Next isDisabled={(page + 1) * 100 >= content.total || contentLoading} onPress={() => setPage(page + 1)}>
                  {text("下一页", "Next")}<Pagination.NextIcon />
                </Pagination.Next>
              </Pagination.Item>
            </Pagination.Content>
          </Pagination>
        )}
      </section>}
            </li>
          ))}
        </ul>
      )}
      <ConfirmAction isOpen={deleteTarget !== null} title={text("删除规则集？", "Delete rule set?")}
        cancelLabel={text("取消", "Cancel")} confirmLabel={text("确认删除", "Delete subscription")}
        onCancel={() => setDeleteTarget(null)}
        onConfirm={() => { if (deleteTarget) void mutate({ kind: "remove", rows: deleteTarget }); }}
        pending={pending?.kind === "remove"} disabled={locked} error={deleteError}>
        {t("rulesets_delete_confirm").replace("{name}", deleteTarget?.map(row => row.name).join("、") ?? "")}
      </ConfirmAction>
    </div>
  );
}
