import { Checkbox, Input, Spinner, Table } from "@heroui/react";
import { CircleAlert, CircleCheck } from "lucide-react";
import { memo, useMemo } from "react";
import { EgressIcon } from "../../components/EgressIcon";
import { Choice } from "../../components/ui/Choice";
import { Toggle } from "../../components/ui/Toggle";
import { useI18n } from "../../i18n/i18n";
import type { RoutingRule, RoutingSnapshot } from "../../platform/services";

export type DraftRule = RoutingRule & {
  id: string;
  error?: string;
  validating?: boolean;
  dirty?: boolean;
};

type RuleTableProps = {
  activeRules: DraftRule[];
  outbounds: RoutingSnapshot["outbounds"];
  outboundLabel: (id: string) => string;
  selected: Set<string>;
  setSelected: (value: Set<string>) => void;
  updateRule: (id: string, patch: Partial<RoutingRule>) => void;
};

// Drafting a new rule or opening a menu should not re-render every editable row.
export const RuleTable = memo(function RuleTable({
  activeRules, outbounds, outboundLabel, selected, setSelected, updateRule,
}: RuleTableProps) {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const items = useMemo(() => (outbounds ?? []).map(({ id }) => ({ id, label: outboundLabel(id) })), [outbounds, outboundLabel]);
  const checked = activeRules.filter(rule => selected.has(rule.id)).length;
  const selectAll = text("全选当前规则", "Select all current rules");

  // Edits and row selection are independent. Only checkboxes change the bulk action target.
  return (
    <Table className="routing-grid">
      <Table.ScrollContainer>
        <Table.Content aria-label={text("分流规则", "Routing rules")}>
          <Table.Header>
            <Table.Column aria-label={selectAll}>
              <Checkbox slot={null} aria-label={selectAll} isSelected={checked === activeRules.length}
                isIndeterminate={checked > 0 && checked < activeRules.length}
                onChange={all => setSelected(new Set(all ? activeRules.map(rule => rule.id) : []))}>
                <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content>
              </Checkbox>
            </Table.Column>
            <Table.Column>{text("启用", "Enabled")}</Table.Column>
            <Table.Column isRowHeader>{text("匹配值", "Match value")}</Table.Column>
            <Table.Column>{t("routing_col_nic")}</Table.Column>
            <Table.Column>{text("状态", "Status")}</Table.Column>
          </Table.Header>
          <Table.Body>
            {activeRules.map(item => (
              <Table.Row key={item.id} id={item.id} textValue={item.value}
                className={`routing-row${selected.has(item.id) ? " is-selected" : ""}${item.error ? " has-error" : ""}${item.disabled ? " is-disabled" : ""}`}>
                <Table.Cell>
                  <Checkbox slot={null} aria-label={text(`选择 ${item.value}`, `Select ${item.value}`)} isSelected={selected.has(item.id)}
                    onChange={on => {
                      const next = new Set(selected);
                      if (on) next.add(item.id); else next.delete(item.id);
                      setSelected(next);
                    }}>
                    <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content>
                  </Checkbox>
                </Table.Cell>
                <Table.Cell>
                  <Toggle label={text(`启用规则 ${item.value}`, `Enable rule ${item.value}`)} checked={!item.disabled}
                    onChange={on => updateRule(item.id, { disabled: !on })} />
                </Table.Cell>
                <Table.Cell>
                  <Input className="routing-cell-input" value={item.value} autoComplete="off" spellCheck={false}
                    aria-label={text(`匹配值：${item.value}`, `Match value: ${item.value}`)} aria-invalid={Boolean(item.error)}
                    onChange={event => updateRule(item.id, { value: event.target.value })} />
                </Table.Cell>
                <Table.Cell>
                  <Choice label={text(`出口：${item.value}`, `Egress: ${item.value}`)} className="routing-cell-dropdown"
                    value={item.outbound} icon={<EgressIcon outbound={item.outbound} />}
                    items={items.some(option => option.id === item.outbound)
                      ? items : [...items, { id: item.outbound, label: outboundLabel(item.outbound) }]}
                    onChange={outbound => updateRule(item.id, { outbound })} />
                </Table.Cell>
                <Table.Cell>
                  {item.validating
                    ? <span className="routing-rule-status"><Spinner aria-hidden="true" size="sm" />{text("校验中", "Validating")}</span>
                    : item.error
                    ? <span className="routing-rule-status is-error" title={item.error}><CircleAlert size={15} />{item.error}</span>
                    : item.disabled ? <span className="routing-rule-status">{text("已禁用", "Disabled")}</span>
                    : <span className="routing-rule-status is-valid"><CircleCheck size={15} />{text("有效", "Valid")}</span>}
                </Table.Cell>
              </Table.Row>
            ))}
          </Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table>
  );
});
