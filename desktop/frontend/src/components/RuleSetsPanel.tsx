import { Panel, DialogBackdrop } from "./ui/Surfaces";
import { Button, Chip, FieldError, Input, Label, Modal, SearchField, Spinner, Table, TextField } from "@heroui/react";
import { Notice } from "./ui/Notice";
import { Choice } from "./ui/Choice";
import { ChevronDown, ChevronRight, Plus, RotateCw, Trash2 } from "lucide-react";
import { useCallback, useEffect, useId, useRef, useState } from "react";
import { appServices, type RuleSet, type RuleSetEntries, type RuleSetSnapshot } from "../platform/services";
import { useI18n } from "../i18n/i18n";

export type RuleSetOutboundOption = { id: string; label: string };

type Mutation =
  | { kind: "add" }
  | { kind: "update" | "toggle" | "remove"; set: RuleSet };

const sample: RuleSetSnapshot = {
  revision: "preview",
  sets: [{ id: "preview-steam", name: "Steam · 示例", url: "https://rules.example.com/steam.yaml", outbound: "direct", entry_count: 3, format: "clash-provider" }],
};

function isSnapshot(value: RuleSetSnapshot | null): value is RuleSetSnapshot {
  return typeof value?.revision === "string" && value.revision.length > 0 && Array.isArray(value.sets);
}

type DraftRuleSet = {
  name: string;
  url: string;
  outbound: string;
  priority: string;
};

const emptyDraft: DraftRuleSet = { name: "", url: "", outbound: "direct", priority: "0" };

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
  onChanged,
}: {
  preview?: boolean;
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
  const [deleteTarget, setDeleteTarget] = useState<RuleSet | null>(null);
  const [deleteError, setDeleteError] = useState("");
  const [snapshot, setSnapshot] = useState<RuleSetSnapshot | null>(null);
  const sets = snapshot?.sets ?? [];
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [pending, setPending] = useState<Mutation | null>(null);
  const writing = useRef(false);
  const generation = useRef(0);
  const [draft, setDraft] = useState<DraftRuleSet>(emptyDraft);
  const [notice, setNotice] = useState<{ intent: "success" | "error"; message: string } | null>(null);
  const invalidResponse = text("规则集版本缺失，请重新读取或重启后台。", "Missing rule set revision. Reload or restart the agent.");
  const locked = preview || loading || !snapshot || pending !== null;
  const active = (kind: Mutation["kind"], id: string) =>
    pending && pending.kind !== "add" && pending.kind === kind && pending.set.id === id;

  const load = useCallback(async () => {
    const request = ++generation.current;
    setLoading(true);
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

  const selected = sets.find((set) => set.id === selectedID);
  useEffect(() => {
    if (selectedID) contentPanel.current?.scrollIntoView?.({ block: "nearest" });
  }, [selectedID]);
  useEffect(() => {
    if (!selected) { setContent(null); return; }
    let cancelled = false;
    setContent(null);
    setContentError("");
    setContentLoading(true);
    const timer = window.setTimeout(() => {
      const example = ["steampowered.com", "steamcommunity.com", "steamcontent.com"].filter((value) => value.includes(query.toLowerCase().trim()));
      const request = preview
        ? Promise.resolve({ entries: example.map((value) => ({ kind: "domain_suffix", value })), total: example.length, downloaded: true })
        : appServices.ruleSets.entries(selected.id, query, page * 100, 100);
      request.then((result) => { if (!cancelled) setContent(result); })
        .catch((reason) => { if (!cancelled) setContentError(String(reason)); })
        .finally(() => { if (!cancelled) setContentLoading(false); });
    }, 180);
    return () => { cancelled = true; window.clearTimeout(timer); };
  }, [selected, query, page, preview]);
  const chooseSet = (id: string) => { setSelectedID(current => current === id ? "" : id); setQuery(""); setPage(0); };
  const kindLabel = (kind: string) => ({ domain: text("完整域名", "Domain"), domain_suffix: text("域名后缀", "Domain suffix"), domain_keyword: text("域名关键词", "Domain keyword"), domain_regex: text("域名正则", "Domain regex"), ip_cidr: "IP / CIDR" }[kind] ?? kind);

  const priorityValid = /^\d+$/.test(draft.priority) && Number(draft.priority) <= 999;
  const canAdd = priorityValid && !!draft.name.trim() && !!draft.url.trim();

  const mutate = async (action: Mutation) => {
    if (locked || writing.current || !snapshot || (action.kind === "add" && !canAdd)) return;
    writing.current = true;
    const request = ++generation.current;
    const revision = snapshot.revision;
    setPending(action);
    setNotice(null);
    setDeleteError("");
    try {
      let saved: RuleSetSnapshot;
      if (action.kind === "update") {
        saved = await appServices.ruleSets.update(action.set.id, revision);
      } else {
        const next = action.kind === "add"
          ? [...sets, {
              id: "", // The agent assigns the persistent ID.
              name: draft.name.trim(),
              url: draft.url.trim(),
              outbound: draft.outbound,
              priority: Number(draft.priority),
            }]
          : action.kind === "remove"
            ? sets.filter(row => row.id !== action.set.id)
            : sets.map(row => row.id === action.set.id ? { ...row, disabled: !row.disabled } : row);
        saved = await appServices.ruleSets.save(next, revision);
      }
      if (request !== generation.current) return;
      if (!isSnapshot(saved)) throw new Error(invalidResponse);
      setSnapshot(saved);
      if (action.kind === "add") setDraft(current => current === draft ? emptyDraft : current);
      if (action.kind === "remove") {
        setDeleteTarget(null);
        if (selectedID === action.set.id) chooseSet(action.set.id);
      }
      if (action.kind === "update") {
        setSelectedID(action.set.id);
        setQuery("");
        setPage(0);
      }
      setNotice({ intent: "success", message: t(action.kind === "update" ? "rulesets_update_success" : "rulesets_save_success") });
    } catch (reason) {
      if (request !== generation.current) return;
      // A write may have reached the agent even when its response was lost.
      // Re-read once, preserving the draft. Never replay a mutation.
      const current = await load();
      if (action.kind === "remove" && current?.revision === revision) {
        setDeleteError(String(reason));
      } else {
        setDeleteTarget(null);
        const label = action.kind === "update" ? "rulesets_update_failed" : "rulesets_save_failed";
        setNotice({ intent: "error", message: t(label).replace("{error}", String(reason)) });
      }
      return;
    } finally {
      writing.current = false;
      setPending(null);
    }
    onChanged?.();
  };

  return (
    <div className="routing-rulesets-surface">
      <div className="routing-rulesets-heading">
        <h2>{text("订阅管理", "Subscription management")}</h2>
        <p>{t("rulesets_hint")}</p>
      </div>
      {preview && <Notice intent="info">{text("浏览器预览 · 以下为示例规则，未连接桌面服务。", "Browser preview · Sample rules only; desktop service is disconnected.")}</Notice>}
      {notice && (
        <Notice intent={notice.intent}>
          {notice.message}
        </Notice>
      )}
      <Panel className="ruleset-add-section">
      <h3 className="ruleset-add-title">{text("添加订阅", "Add subscription")}</h3>
      <div className="routing-rulesets-add">
        <TextField value={draft.name} onChange={name => setDraft({ ...draft, name })}>
          <Label>{t("rulesets_col_name")}</Label>
          <Input placeholder={t("rulesets_name_placeholder")} />
        </TextField>
        <TextField className="routing-rulesets-url" type="url" value={draft.url} onChange={url => setDraft({ ...draft, url })}>
          <Label>{t("rulesets_col_url")}</Label>
          <Input placeholder={t("rulesets_url_placeholder")} />
        </TextField>
        <Choice label={t("rulesets_col_outbound")} caption={t("rulesets_col_outbound")}
          items={outbounds} value={draft.outbound} onChange={outbound => setDraft({ ...draft, outbound })} />
        <TextField value={draft.priority} inputMode="numeric" isInvalid={!priorityValid}
          onChange={priority => setDraft({ ...draft, priority })}>
          <Label>{text("优先级", "Priority")}</Label>
          <Input placeholder={t("rulesets_priority").replace("{priority}", "0–999")} />
          <FieldError>{text("请输入 0–999 的整数", "Enter an integer from 0 to 999")}</FieldError>
        </TextField>
        <Button
          isDisabled={locked || !canAdd}
          onPress={() => void mutate({ kind: "add" })}
          size="sm">{pending?.kind === "add" ? <Spinner aria-hidden="true" size="sm" /> : <Plus size={17} />}{t("rulesets_add")}</Button>
      </div>
      <p className="routing-rulesets-note">{t("rulesets_restart_hint")}</p>
      </Panel>
      <div className="ruleset-list-heading"><h3>{text("已添加的订阅", "Your subscriptions")}</h3><span>{text(`${sets.length} 个订阅`, `${sets.length} subscriptions`)}</span></div>
      {loading ? (
        <span className="hm-loading" role="status"><Spinner aria-hidden="true" size="sm" />{t("rulesets_loading")}</span>
      ) : loadError ? (
        <Notice intent="error">{loadError} <Button onPress={() => void load()} variant="secondary" size="sm">{text("重新读取规则集", "Retry loading rule sets")}</Button></Notice>
      ) : sets.length === 0 ? (
        <p className="routing-rulesets-empty">{t("rulesets_empty")}</p>
      ) : (
        <ul className="routing-rulesets-list">
          {sets.map((set) => (
            <li key={set.id} className={`routing-rulesets-row${set.disabled ? " is-disabled" : ""}`}>
              <div className="routing-rulesets-main">
                <div className="ruleset-title-line"><span className="routing-rulesets-name">{set.name}</span><Chip color={set.disabled ? "default" : "success"} variant="soft" size="sm">{set.disabled ? t("rulesets_disabled") : text("已启用", "Enabled")}</Chip></div>
                <span className="ruleset-source">{set.url}</span>
                <span className="routing-rulesets-meta">
                  {(outbounds.find((option) => option.id === set.outbound)?.label) ?? set.outbound.replace(/^nic_/, "")}
                  {" · "}
                  {t("rulesets_priority").replace("{priority}", String(set.priority ?? 0))}
                  {set.entry_count !== undefined
                    ? ` · ${t("rulesets_entries").replace("{count}", String(set.entry_count)).replace("{format}", set.format ?? "")}${set.ignored_count ? ` · ${t("rulesets_ignored").replace("{count}", String(set.ignored_count))}` : ""}`
                    : ` · ${t("rulesets_never_fetched")}`}
                  {set.updated_at ? ` · ${formatTime(set.updated_at, locale)}` : ""}
                </span>
                {set.last_error && (
                  <span className="routing-rulesets-error" title={set.last_error}>{set.last_error}</span>
                )}
              </div>
              <div className="routing-rulesets-actions">
                <Button
                  size="sm"
                  aria-expanded={selected?.id === set.id}
                  aria-controls={selected?.id === set.id ? contentID : undefined}
                  onPress={() => chooseSet(set.id)}
                  variant="ghost">{selected?.id === set.id ? <ChevronDown size={15} /> : <ChevronRight size={15} />}{selected?.id === set.id ? text("收起内容", "Hide contents") : text("查看内容", "View contents")}</Button>
                <Button
                  size="sm"
                  isDisabled={locked}
                  onPress={() => void mutate({ kind: "update", set })}
                  variant="secondary">{active("update", set.id) ? <Spinner aria-hidden="true" size="sm" /> : <RotateCw size={17} />}{t("rulesets_update_now")}</Button>
                <Button
                  size="sm"
                  isDisabled={locked}
                  onPress={() => void mutate({ kind: "toggle", set })}
                  variant="secondary">{active("toggle", set.id) && <Spinner aria-hidden="true" size="sm" />}{set.disabled ? t("rulesets_enable") : t("rulesets_disable")}</Button>
                <Button
                  size="sm"
                  isDisabled={locked}
                  onPress={() => { setDeleteError(""); setDeleteTarget(set); }}
                  variant="ghost"><Trash2 size={15} />{t("rulesets_delete")}</Button>
              </div>
      {selected?.id === set.id && <section id={contentID} ref={contentPanel} className="ruleset-content" aria-label={text("规则集内容", "Rule set contents")}>
        <div className="ruleset-content-heading"><div><p>{text("已下载并解析的条目；实际出口还受手动规则和优先级影响。", "Downloaded entries; manual rules and priorities also affect routing.")}</p></div>
          <Chip color={selected.disabled ? "default" : "success"} variant="soft" size="sm">{selected.disabled ? t("rulesets_disabled") : text("已启用", "Enabled")}</Chip>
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
        {content && content.total > 100 && <div className="ruleset-pagination"><Button isDisabled={page === 0 || contentLoading} onPress={() => setPage(page - 1)} variant="secondary" size="sm">{text("上一页", "Previous")}</Button><span>{page + 1} / {Math.ceil(content.total / 100)}</span><Button
          isDisabled={(page + 1) * 100 >= content.total || contentLoading}
          onPress={() => setPage(page + 1)}
          variant="secondary"
          size="sm">{text("下一页", "Next")}</Button></div>}
      </section>}
            </li>
          ))}
        </ul>
      )}
      <DialogBackdrop isOpen={deleteTarget !== null} onOpenChange={open => { if (!open && !pending) setDeleteTarget(null); }}>
        <Modal.Container size="md" placement="center">
          <Modal.Dialog>
          <Modal.Header><Modal.Heading>{text("删除规则集？", "Delete rule set?")}</Modal.Heading></Modal.Header>
          <Modal.Body><p>{t("rulesets_delete_confirm").replace("{name}", deleteTarget?.name ?? "")}</p>{deleteError && <Notice intent="error">{deleteError}</Notice>}</Modal.Body>
          <Modal.Footer><Button isDisabled={!!pending} onPress={() => setDeleteTarget(null)} variant="secondary" size="sm">{text("取消", "Cancel")}</Button><Button
            isDisabled={locked}
            onPress={() => deleteTarget && void mutate({ kind: "remove", set: deleteTarget })}
            size="sm">{pending?.kind === "remove" && <Spinner aria-hidden="true" size="sm" />}{text("确认删除", "Delete subscription")}</Button></Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>
    </div>
  );
}
