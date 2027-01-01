import { allowsProxy, proxyOutbound, proxyRoute } from "./proxies";
import { Checkbox, Input, Spinner, Table } from "@heroui/react";
import { CircleAlert, CircleCheck } from "lucide-react";
import { memo } from "react";
import { EgressIcon } from "../../components/EgressIcon";
import { Choice, type ChoiceItem } from "../../components/ui/Choice";
import { Toggle } from "../../components/ui/Toggle";
import { useI18n } from "../../i18n/i18n";
import type { RoutingRule } from "../../platform/services";
import { dynamicTarget, isRemoteExit, matchesIP, matchesTarget, type RemoteTarget } from "../../state/multipath";

export type DraftRule = RoutingRule & {
  id: string;
  error?: string;
  validating?: boolean;
  dirty?: boolean;
};

type RuleTableProps = {
  activeRules: DraftRule[];
  options: ChoiceItem[];
  proxies: ChoiceItem[];
  proxyEgress: ChoiceItem[];
  showDNS?: boolean;
  targets: ReadonlyMap<string, RemoteTarget>;
  draftError: (rule: DraftRule) => string | undefined;
  outboundLabel: (id: string) => string;
  selected: Set<string>;
  setSelected: (value: Set<string>) => void;
  updateRule: (id: string, patch: Partial<RoutingRule>) => void;
};

// Drafting a new rule or opening a menu should not re-render every editable row.
export const RuleTable = memo(function RuleTable({
  activeRules, options, proxies, proxyEgress, showDNS, targets, outboundLabel, selected, setSelected, updateRule, draftError,
}: RuleTableProps) {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const showProxy = proxies.length > 1;
  const checked = activeRules.filter(rule => selected.has(rule.id)).length;
  const selectAll = text("全选当前规则", "Select all current rules");

  // Edits and row selection are independent. Only checkboxes change the bulk action target.
  return (
    <Table className={`routing-grid${showProxy ? " with-proxies" : ""}${showDNS ? " with-dns" : ""}`}>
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
            {showProxy && <Table.Column>{text("代理服务器", "Proxy server")}</Table.Column>}
            {showDNS && <Table.Column>{text("DNS 服务器", "DNS server")}</Table.Column>}
            {showDNS && <Table.Column>{text("DNS 查询类型", "DNS query type")}</Table.Column>}
            <Table.Column>{text("状态", "Status")}</Table.Column>
          </Table.Header>
          <Table.Body>
            {activeRules.map(item => {
              const { base, proxy } = proxyRoute(item.outbound);
              const remote = isRemoteExit(item.outbound);
              const target = targets.get(item.outbound);
              const stale = remote && !matchesTarget(item, target);
              const error = draftError(item);
              // Preserve ordinary IP rules. Only an explicit rebind of a stale
              // exit can replace the old address with its new paired address.
              const items = proxy ? proxyEgress : item.match_type === "ip" && targets.size
                ? options.filter(option => !isRemoteExit(option.id) || dynamicTarget(targets.get(option.id)?.address) || matchesIP(item.value, targets.get(option.id)?.ip)
                    || (stale && option.id === item.outbound))
                : options;
              const endpoint = item.remote_target ?? (!stale ? target?.address : undefined);
              // A valid IP already shows the address in the input and the port
              // in Status. Keep that case as compact as a local rule.
              const showTarget = remote && (item.match_type !== "ip" || stale || item.disabled || !!error);
              const detailId = showTarget || error ? `rule-detail-${item.id}` : undefined;
              const problem = !stale ? text("无效", "Invalid")
                : target ? text("目标变更", "Changed") : text("不可用", "Missing");
              const help = stale
                ? item.disabled ? text("重选出口后可启用", "Reselect the exit to enable this rule.")
                  : text("请重选出口或禁用此规则", "Reselect the exit or disable this rule.")
                : error;
              return <Table.Row key={item.id} id={item.id} textValue={item.value}
                className={`routing-row${selected.has(item.id) ? " is-selected" : ""}${error ? " has-error" : ""}${item.disabled ? " is-disabled" : ""}`}>
                <Table.Cell>
                  <div className="routing-control">
                    <Checkbox slot={null} aria-label={text(`选择 ${item.value}`, `Select ${item.value}`)} isSelected={selected.has(item.id)}
                      onChange={on => {
                        const next = new Set(selected);
                        if (on) next.add(item.id); else next.delete(item.id);
                        setSelected(next);
                      }}>
                      <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control></Checkbox.Content>
                    </Checkbox>
                  </div>
                </Table.Cell>
                <Table.Cell>
                  <div className="routing-control">
                    <Toggle label={text(`启用规则 ${item.value}`, `Enable rule ${item.value}`)} checked={!item.disabled}
                      disabled={stale && item.disabled}
                      onChange={on => updateRule(item.id, { disabled: !on })} />
                  </div>
                </Table.Cell>
                <Table.Cell>
                  <Input className="routing-cell-input" value={item.value} autoComplete="off" spellCheck={false} readOnly={remote && !dynamicTarget(endpoint) && item.match_type === "ip"}
                    aria-label={text(`匹配值：${item.value}`, `Match value: ${item.value}`)} aria-invalid={Boolean(error && !stale)}
                    aria-describedby={error && !stale ? detailId : undefined}
                    onChange={event => updateRule(item.id, { value: event.target.value })} />
                  {detailId && <div id={detailId} className="routing-rule-detail" data-copyable="">
                    {showTarget && <span className="routing-endpoint">
                      {endpoint === "dual" ? "IPv4 + IPv6 · TCP / UDP" :
                        endpoint === "public" ? text("公网 IPv4 · TCP / UDP", "Public IPv4 · TCP / UDP") : endpoint ? `TCP ${endpoint}` : text("未绑定目标", "Unbound target")}
                      {stale && target && ` → ${target.address === "dual" ? "IPv4 + IPv6" : target.address === "public" ? text("公网 IPv4", "Public IPv4") : target.address}`}
                    </span>}
                    {help && <span className="routing-rule-help">{help}</span>}
                  </div>}
                </Table.Cell>
                <Table.Cell>
                  <Choice label={text(`出口：${item.value}`, `Egress: ${item.value}`)} className="routing-cell-dropdown"
                    invalid={stale && Boolean(error)}
                    value={stale ? "" : base} icon={<EgressIcon outbound={base} />}
                    descriptionId={remote ? detailId : undefined}
                    selectedText={remote && !item.outbound.startsWith("remote_gw_") ? item.outbound : undefined}
                    placeholder={remote ? item.outbound : undefined}
                    items={remote || items.some(option => option.id === base)
                      ? items : [...items, { id: base, label: outboundLabel(base) }]}
                    onChange={outbound => {
                      const next = targets.get(outbound);
                      const rebind = next?.ip && item.match_type === "ip" && !matchesIP(item.value, next.ip);
                      updateRule(item.id, { outbound: proxyOutbound(outbound, proxy), remote_target: next?.address, ...(rebind ? { value: next.ip } : {}) });
                    }} />
                </Table.Cell>
                {showProxy && <Table.Cell>
                  <Choice label={text(`代理服务器：${item.value}`, `Proxy server: ${item.value}`)}
                    className="routing-cell-dropdown" disabled={!allowsProxy(base)} items={proxies}
                    value={proxy || "none"} placeholder={text("代理不可用", "Proxy unavailable")}
                    onChange={id => updateRule(item.id, { outbound: proxyOutbound(base, id) })} />
                </Table.Cell>}
                {showDNS && <Table.Cell>
                  <Input className="routing-cell-input" value={item.dns_server ?? ""} autoComplete="off" spellCheck={false}
                    aria-label={text(`DNS 服务器：${item.value}`, `DNS server: ${item.value}`)}
                    placeholder={text("默认", "Default")}
                    onChange={event => updateRule(item.id, { dns_server: event.target.value || undefined })} />
                </Table.Cell>}
                {showDNS && <Table.Cell>
                  <Choice label={text(`DNS 查询类型：${item.value}`, `DNS query type: ${item.value}`)}
                    className="routing-cell-dropdown"
                    value={item.dns_query_type || "both"}
                    items={[
                      { id: "both", label: text("A + AAAA", "A + AAAA") },
                      { id: "A", label: "A" },
                      { id: "AAAA", label: "AAAA" },
                    ]}
                    onChange={id => updateRule(item.id, { dns_query_type: id === "both" ? undefined : id })} />
                </Table.Cell>}
                <Table.Cell>
                  {item.validating
                    ? <span className="routing-rule-status"><Spinner aria-hidden="true" size="sm" />{text("校验中", "Checking")}</span>
                    : error
                    ? <span className="routing-rule-status is-error" title={error} aria-describedby={detailId}>
                        <CircleAlert size={15} />{problem}
                      </span>
                    : item.disabled ? <span className="routing-rule-status">{text("已禁用", "Disabled")}</span>
                    : <span className="routing-rule-status is-valid"><CircleCheck size={15} />{target && item.match_type === "ip"
                      ? dynamicTarget(target.address) ? "TCP / UDP" : `TCP ${target.port}` : text("有效", "Valid")}</span>}
                </Table.Cell>
              </Table.Row>;
            })}
          </Table.Body>
        </Table.Content>
      </Table.ScrollContainer>
    </Table>
  );
});
