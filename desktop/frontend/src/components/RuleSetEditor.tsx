import { Button, Checkbox, Disclosure, FieldError, Input, Label, Spinner, TextField } from "@heroui/react";
import { Plus, Save } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "../i18n/i18n";
import type { RuleSet } from "../platform/services";
import { Panel } from "./ui/Surfaces";
import { Notice } from "./ui/Notice";
import { Choice, type ChoiceItem } from "./ui/Choice";

export type DraftRuleSet = {
  name: string; url: string; outbound: string; priority: string;
  interval: string; manualFirst: boolean;
};
export const emptyDraft: DraftRuleSet = {
  name: "", url: "", outbound: "direct", priority: "0", interval: "0", manualFirst: false,
};
const validNumber = (value: string, max: number) => /^\d+$/.test(value) && Number(value) <= max;

type Props = {
  editing?: RuleSet;
  draft: DraftRuleSet;
  setDraft: (next: DraftRuleSet) => void;
  outbounds: ChoiceItem[];
  order: string[];
  locked: boolean;
  busy: boolean;
  full: boolean;
  save: () => void;
  cancel: () => void;
};

export function RuleSetEditor({ editing, draft, setDraft, outbounds, order, locked, busy, full, save, cancel }: Props) {
  const { t, locale } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const priorityOK = validNumber(draft.priority, 999);
  const intervalOK = validNumber(draft.interval, 8760);
  const host = useRef<HTMLDivElement>(null);
  const missing = !outbounds.some(option => option.id === draft.outbound);
  const choices = missing && editing ? [...outbounds, { id: draft.outbound, label: text("原出口不可用", "Original exit unavailable"), disabled: true }] : outbounds;
  const changingSource = editing && editing.url !== draft.url.trim();
  const valid = priorityOK && intervalOK && !!draft.name.trim() && !!draft.url.trim() &&
    (!missing || editing?.outbound === draft.outbound) && (editing || !full);
  const preset = ["0", "24", "168"].includes(draft.interval);
  const [custom, setCustom] = useState(!preset);
  useEffect(() => {
    if (draft === emptyDraft) setCustom(false);
    else if (!preset) setCustom(true);
  }, [draft, preset]);
  useEffect(() => {
    if (!editing) return;
    host.current?.scrollIntoView?.({ block: "nearest", behavior: "smooth" });
    host.current?.querySelector("input")?.focus({ preventScroll: true });
  }, [editing?.id]);
  return <div ref={host}>
    <Panel className="ruleset-add-section">
      <div className="ruleset-editor-title">
        <h3 className="ruleset-add-title">{editing ? text("编辑订阅", "Edit subscription") : text("添加订阅", "Add subscription")}</h3>
        {editing && <Button size="sm" variant="ghost" isDisabled={busy} onPress={cancel}>{text("取消编辑", "Cancel edit")}</Button>}
      </div>
      <div className="routing-rulesets-add">
        <TextField value={draft.name} onChange={name => setDraft({ ...draft, name })}>
          <Label>{t("rulesets_col_name")}</Label>
          <Input placeholder={t("rulesets_name_placeholder")} maxLength={64} />
        </TextField>
        <TextField className="routing-rulesets-url" type="url" value={draft.url} onChange={url => setDraft({ ...draft, url })}>
          <Label>{t("rulesets_col_url")}</Label>
          <Input placeholder={t("rulesets_url_placeholder")} maxLength={2048} />
        </TextField>
        <Choice label={t("rulesets_col_outbound")} caption={t("rulesets_col_outbound")}
          items={choices} value={draft.outbound} onChange={outbound => setDraft({ ...draft, outbound })} />
        <TextField value={draft.priority} inputMode="numeric" isInvalid={!priorityOK}
          onChange={priority => setDraft({ ...draft, priority })}>
          <Label>{text("优先级", "Priority")}</Label>
          <Input placeholder="0–999" />
          <FieldError>{text("请输入 0–999 的整数", "Enter an integer from 0 to 999")}</FieldError>
        </TextField>
        <Button isDisabled={locked || !valid || (custom && Number(draft.interval) === 0)} onPress={save} size="sm">
          {busy ? <Spinner aria-hidden="true" size="sm" /> : editing ? <Save size={16} /> : <Plus size={16} />}
          {editing ? text("保存修改", "Save changes") : t("rulesets_add")}
        </Button>
      </div>
      <p className="routing-rulesets-note">{changingSource
        ? text("更换地址会停用原内容并重新下载，失败可重试。", "Changing the URL retires the old content and starts a new download.")
        : editing ? text("仅修改名称、优先级或更新间隔会保留现有内容。修改出口后需要重启 TUN。", "Name, priority and schedule keep the existing content. Restart TUN after changing the outbound.")
        : full ? text("已达到 16 个订阅的上限。", "The limit of 16 subscriptions has been reached.")
        : text("添加后自动下载。首次下载成功后，启动或重启 TUN 以加载规则。", "Downloads on add. Start or restart TUN after the first download.")}</p>
      <Disclosure className="ruleset-options" defaultExpanded={!!editing}>
        <Disclosure.Heading level={4}><Disclosure.Trigger>
          <Disclosure.Indicator />{text("更新与优先级", "Schedule and priority")}
        </Disclosure.Trigger></Disclosure.Heading>
        <Disclosure.Content><Disclosure.Body>
          <div className="ruleset-options-fields">
            <Choice label={text("自动更新", "Auto-update")} caption={text("自动更新", "Auto-update")}
              value={custom ? "custom" : draft.interval}
              onChange={value => { setCustom(value === "custom"); setDraft({ ...draft, interval: value === "custom" ? "12" : value }); }}
              items={[
                { id: "0", label: text("仅手动", "Manual only") }, { id: "24", label: text("每天", "Daily") },
                { id: "168", label: text("每周", "Weekly") }, { id: "custom", label: text("自定义", "Custom") },
              ]} />
            {(custom || !preset) && <TextField value={draft.interval} inputMode="numeric" isInvalid={!intervalOK || Number(draft.interval) === 0}
              onChange={interval => setDraft({ ...draft, interval })}>
              <Label>{text("间隔（小时）", "Interval (hours)")}</Label><Input />
              <FieldError>{text("请输入 1–8760 的整数", "Enter 1 to 8760 hours")}</FieldError>
            </TextField>}
            <Checkbox isSelected={draft.manualFirst} onChange={manualFirst => setDraft({ ...draft, manualFirst })}>
              <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                <span>{text("手动规则优先于此订阅", "Prefer manual rules over this subscription")}</span>
              </Checkbox.Content>
            </Checkbox>
          </div>
          <p className="routing-rulesets-note">{text("手动匹配顺序", "Manual order")} · {order.map((kind, index) => kind + " " + (2 - index)).join(" → ")}{text("。", ". ")}{text("同分时进程和域名优先于订阅，IP 排在订阅后。后台运行且订阅启用时才自动检查。", "Ties favor process and domain rules over lists, and lists over IP rules. Only enabled subscriptions refresh while the agent runs.")}</p>
        </Disclosure.Body></Disclosure.Content>
      </Disclosure>
      <Notice visible={!draft.manualFirst && priorityOK && Number(draft.priority) > 0} intent="warning">
          {Number(draft.priority) > 2
            ? text("此优先级高于按当前顺序保存的全部手动规则，包括拒绝规则。", "This outranks all manual rules saved with this order, including rejects.")
            : text("此优先级可能覆盖手动例外。", "This priority can override manual exceptions.")}
          {text("可在「更新与优先级」中改为手动规则优先。", "To preserve exceptions, prefer manual rules in Schedule and priority.")}
        </Notice>
    </Panel>
  </div>;
}
