import { memo, useCallback, useMemo } from "react";
import {
  checkboxClassNames, createTableColumn, DataGrid, DataGridBody, DataGridCell,
  DataGridHeader, DataGridHeaderCell, DataGridRow, Dropdown, Input, Option,
  Spinner, Switch, type TableColumnDefinition, type TableRowId,
} from "@fluentui/react-components";
import { CheckmarkCircle16Regular, ErrorCircle16Regular } from "@fluentui/react-icons";
import { EgressIcon } from "../../components/EgressIcon";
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
  selected: Set<TableRowId>;
  setSelected: (value: Set<TableRowId>) => void;
  updateRule: (id: string, patch: Partial<RoutingRule>) => void;
};

// Drafting a new rule or opening a menu should not re-render every editable row.
export const RuleTable = memo(function RuleTable({
  activeRules, outbounds, outboundLabel, selected, setSelected, updateRule,
}: RuleTableProps) {
  const { locale, t } = useI18n();
  const text = useCallback((zh: string, en: string) => locale === "en" ? en : zh, [locale]);
  const columns: TableColumnDefinition<DraftRule>[] = useMemo(() => [
    createTableColumn<DraftRule>({
      columnId: "enabled",
      renderHeaderCell: () => text("启用", "Enabled"),
      renderCell: (item) => <Switch checked={!item.disabled} aria-label={text(`启用规则 ${item.value}`, `Enable rule ${item.value}`)} onChange={(_, data) => updateRule(item.id, { disabled: !data.checked })} />,
    }),
    createTableColumn<DraftRule>({
      columnId: "value",
      renderHeaderCell: () => text("匹配值", "Match value"),
      renderCell: (item) => (
        <Input
          aria-label={text(`匹配值：${item.value}`, `Match value: ${item.value}`)} spellCheck={false} autoComplete="off" className="routing-cell-input"
          value={item.value}
          appearance="filled-darker"
          aria-invalid={Boolean(item.error)}
          onChange={(_, data) => updateRule(item.id, { value: data.value })}
        />
      ),
    }),
    createTableColumn<DraftRule>({
      columnId: "outbound",
      renderHeaderCell: () => t("routing_col_nic"),
      renderCell: (item) => (
        <div className="routing-egress">
          <EgressIcon outbound={item.outbound} />
          <Dropdown
            aria-label={text(`出口：${item.value}`, `Egress: ${item.value}`)} className="routing-cell-dropdown"
            appearance="filled-darker"
            value={outboundLabel(item.outbound)}
            selectedOptions={[item.outbound]}
            onOptionSelect={(_, data) => data.optionValue && updateRule(item.id, { outbound: data.optionValue })}
          >
            {(outbounds ?? []).map((outbound) => (
              <Option key={outbound.id} value={outbound.id}>{outboundLabel(outbound.id)}</Option>
            ))}
            {!(outbounds ?? []).some((outbound) => outbound.id === item.outbound) && (
              <Option value={item.outbound}>{outboundLabel(item.outbound)}</Option>
            )}
          </Dropdown>
        </div>
      ),
    }),
    createTableColumn<DraftRule>({
      columnId: "status",
      renderHeaderCell: () => text("状态", "Status"),
      renderCell: (item) => item.validating
        ? <span className="routing-rule-status is-validating"><Spinner size="tiny" />{text("校验中", "Validating")}</span>
        : item.error
          ? <span className="routing-rule-status is-error" title={item.error}><ErrorCircle16Regular /><span>{item.error}</span></span>
          : item.disabled ? <span className="routing-rule-status">{text("已禁用", "Disabled")}</span>
          : <span className="routing-rule-status is-valid"><CheckmarkCircle16Regular />{text("有效", "Valid")}</span>,
    }),
  ], [outboundLabel, outbounds, t, text, updateRule]);

  return (
    <DataGrid
      className="routing-grid"
      items={activeRules}
      columns={columns}
      getRowId={(item) => item.id}
      selectionMode="multiselect"
      selectedItems={selected}
      onSelectionChange={(event, data) => {
        // DataGrid also selects on row clicks; only accept checkbox interactions.
        if (event.target instanceof Element && event.target.closest(`.${checkboxClassNames.root}`)) {
          setSelected(data.selectedItems);
        }
      }}
      sortable={false}
    >
      <DataGridHeader>
        <DataGridRow className="routing-grid-header" selectionCell={{ checkboxIndicator: { "aria-label": text("全选当前规则", "Select all current rules") } }}>
          {({ renderHeaderCell }) => <DataGridHeaderCell>{renderHeaderCell()}</DataGridHeaderCell>}
        </DataGridRow>
      </DataGridHeader>
      <DataGridBody<DraftRule>>
        {({ item, rowId }) => (
          <DataGridRow<DraftRule>
            key={rowId}
            className={`routing-row${selected.has(rowId) ? " is-selected" : ""}${item.error ? " has-error" : ""}${item.disabled ? " is-disabled" : ""}`}
            selectionCell={{ checkboxIndicator: { "aria-label": text(`选择 ${item.value}`, `Select ${item.value}`) } }}
          >
            {({ renderCell, columnId }) => (
              // Control cells hand focus straight to their labelled switch, input or dropdown.
              <DataGridCell focusMode={columnId === "status" ? "cell" : "none"}>{renderCell(item)}</DataGridCell>
            )}
          </DataGridRow>
        )}
      </DataGridBody>
    </DataGrid>
  );
});
