import { Button, Input, Label } from "@heroui/react";
import { ChevronDown, Router, Wifi } from "lucide-react";
import { ProxyChainDialog } from "../../components/ProxyChainDialog";
import type { AdapterDNSConfig } from "../../platform/services";
import { SettingsAddressList } from "../SettingsAddressList";
import type { Preferences } from "./usePreferences";
import { SettingGroup, SettingRow, SettingDropdown, SettingSwitch } from "./Fields";

export function NetworkPreferences({ network }: Pick<Preferences, "network">) {
  const {
    settings, setNetworkDraft, networkValidationAttempted, networkSettings, dnsServers,
    dohServers, dotServers, loading, loadFailed, saving, proxyChainOpen, setProxyChainOpen,
    text, exits, portValues, portErrors, dnsErrors, dohErrors, customDoHMissing, dotErrors,
    customDoTMissing, adapterDNS, adapterDNSErrors, hiddenDoHList, hiddenDoTList,
    splitDNSAdapters, splitDNSRows, splitDNSConfigured, splitDNSId, splitDNSOpen, setSplitDNSOpen,
    patchAndSave, t,
  } = network;

  return (
    <>
      <SettingGroup title={text("DNS 解析", "DNS resolution")}>
        <SettingRow title={text("DNS 解析策略", "DNS resolution policy")} description={networkSettings.dns_policy === "dot"
          ? text("使用下方 DoT 列表，校验服务器证书，失败时不回退明文 DNS。", "Use the DoT list below with certificate verification and no plaintext DNS fallback.")
          : networkSettings.dns_policy === "custom"
            ? text("使用下方 DoH 列表，失败时不回退 DNS。", "Use the DoH list below without DNS fallback.")
          : networkSettings.dns_policy === "off"
            ? text("使用下方 DNS 列表。", "Use the DNS list below.")
            : networkSettings.dns_policy === "auto"
              ? text("优先 DoH，失败后回退 DNS；未添加 DoH 时使用内置服务。", "Try DoH first, then DNS. An empty DoH list uses built-in providers.")
              : text("使用所选内置 DoH 服务。", "Use the selected built-in DoH provider.")}>
          <SettingDropdown
            disabled={loading || loadFailed || saving}
            value={networkSettings.dns_policy}
            options={[
              { value: "auto", label: t("settings_doh_auto") },
              { value: "off", label: t("settings_doh_off") },
              { value: "alidns", label: t("settings_doh_alidns") },
              { value: "dnspod", label: t("settings_doh_dnspod") },
              { value: "google", label: "Google DNS" },
              { value: "custom", label: text("仅使用自定义 DoH", "Custom DoH only") },
              { value: "dot", label: text("仅使用自定义 DoT", "Custom DoT only") },
            ]}
            onChange={(value) => setNetworkDraft((current) => ({ ...current, dns_policy: value }))}
          />
        </SettingRow>
        <div className="settings-resolver-grid">
          <section className="settings-resolver-card" aria-labelledby="settings-dns-list-title">
            <div className="settings-resolver-heading">
              <h3 id="settings-dns-list-title">DNS</h3>
              <span>{text("IPv4 / IPv6 地址", "IPv4 / IPv6 addresses")}</span>
            </div>
            <SettingsAddressList
              disabled={loading || loadFailed || saving} values={dnsServers} label="DNS" minimum={1}
              addLabel={text("添加 DNS", "Add DNS")} removeLabel={text("删除 DNS", "Remove DNS")}
              placeholder="223.5.5.5" errors={networkValidationAttempted ? dnsErrors : []}
              onChange={values => setNetworkDraft(current => ({ ...current, dns_server: values[0], dns_servers: values }))}
            />
            <div className="settings-resolver-note settings-address-hint">{["custom", "dot"].includes(networkSettings.dns_policy)
              ? text("仅用于解析加密 DNS 服务的域名；业务域名仍使用加密查询。", "Only resolves encrypted DNS server hostnames; application domains still use encrypted queries.")
              : text("按列表顺序尝试。", "Tried in list order.")}</div>
          </section>
          {!hiddenDoHList && <section className="settings-resolver-card settings-custom-doh" aria-labelledby="settings-doh-list-title">
            <div className="settings-resolver-heading">
              <h3 id="settings-doh-list-title">DoH</h3>
              <span>{text("自定义 HTTPS 地址", "Custom HTTPS URLs")}</span>
            </div>
            <SettingsAddressList disabled={loading || loadFailed || saving} values={dohServers} label="DoH" type="url"
              addLabel={text("添加 DoH", "Add DoH")} removeLabel={text("删除 DoH", "Remove DoH")}
              placeholder="https://dns.example.com/dns-query"
              emptyHint={text("暂无自定义 DoH", "No custom DoH servers")}
              errors={networkValidationAttempted ? dohErrors : []}
              onChange={values => setNetworkDraft(current => ({ ...current, doh_servers: values }))} />
            <div className="settings-resolver-note">
              {networkValidationAttempted && customDoHMissing
                ? <span className="settings-address-error" aria-live="polite">{text("请添加 DoH 地址，或切换解析策略。", "Add a DoH URL or change the policy.")}</span>
                : <span className="settings-address-hint">{!["auto", "custom"].includes(networkSettings.dns_policy)
                  ? text("当前策略不使用此列表。", "This list is inactive with the current policy.")
                  : text("支持自定义端口、路径和查询参数。", "Supports custom ports, paths, and query parameters.")}</span>}
            </div>
          </section>}
          {!hiddenDoTList && <section className="settings-resolver-card settings-custom-dot" aria-labelledby="settings-dot-list-title">
            <div className="settings-resolver-heading">
              <h3 id="settings-dot-list-title">DoT</h3>
              <span>{text("自定义 TLS 地址", "Custom TLS URLs")}</span>
            </div>
            <SettingsAddressList disabled={loading || loadFailed || saving} values={dotServers} label="DoT" type="url"
              addLabel={text("添加 DoT", "Add DoT")} removeLabel={text("删除 DoT", "Remove DoT")}
              placeholder="tls://dns.alidns.com"
              emptyHint={text("暂无自定义 DoT", "No custom DoT servers")}
              errors={networkValidationAttempted ? dotErrors : []}
              onChange={values => setNetworkDraft(current => ({ ...current, dot_servers: values }))} />
            <div className="settings-resolver-note">
              {networkValidationAttempted && customDoTMissing
                ? <span className="settings-address-error" aria-live="polite">{text("请添加 DoT 地址，或切换解析策略。", "Add a DoT URL or change the policy.")}</span>
                : <span className="settings-address-hint">{networkSettings.dns_policy !== "dot"
                  ? text("选择“仅使用自定义 DoT”后生效。", "Select Custom DoT only to use this list.")
                  : text("默认端口 853；支持域名或 IPv4 / IPv6 地址及自定义端口。", "Default port 853; supports hostnames, IPv4 / IPv6 addresses, and custom ports.")}</span>}
            </div>
          </section>}
        </div>
        <SettingRow
          title={text("网卡 DNS 分流", "Per-adapter split DNS")}
          description={text(
            "为每张已启用的网卡单独配置域名后缀与 DNS：匹配后缀的域名经该网卡解析，其余域名仍走上面的公共 DNS。需虚拟网卡（TUN）模式。",
            "Configure domain suffixes and resolvers per enabled adapter: suffix-matched domains resolve through that adapter, everything else keeps using the public DNS above. Requires TUN mode.",
          )}
        >
          <span className="settings-split-summary">{splitDNSAdapters.length === 0
            ? text("暂无已启用网卡", "No enabled adapters")
            : text(`${splitDNSConfigured} / ${splitDNSAdapters.length} 张网卡已分流`, `${splitDNSConfigured} of ${splitDNSAdapters.length} adapters split`)}</span>
        </SettingRow>
        {splitDNSRows.length === 0
          ? <p className="settings-split-empty">{text("启用网卡后即可为它指定专属域名与 DNS。", "Enable an adapter to give it its own domains and resolvers.")}</p>
          : <div className="settings-split-list" role="list">
            {splitDNSRows.map(row => {
              const entryIndex = adapterDNS.findIndex(item => item.adapter_id === row.id);
              const entry: AdapterDNSConfig = entryIndex >= 0 ? adapterDNS[entryIndex] : { adapter_id: row.id, domains: [], servers: [] };
              const entryErrors = adapterDNSErrors[entryIndex] ?? { domains: [], servers: [], pairInvalid: false };
              const rowInvalid = entryErrors.pairInvalid || entryErrors.domains.some(Boolean) || entryErrors.servers.some(Boolean);
              const showRowError = networkValidationAttempted && rowInvalid;
              const configured = entryIndex >= 0 && entry.domains.length > 0 && entry.servers.length > 0;
              const partial = entryIndex >= 0 && !configured && (entry.domains.length > 0 || entry.servers.length > 0);
              const panelId = `${splitDNSId}-${row.id}`;
              const headingId = `${panelId}-heading`;
              // Rows open on demand; a row that fails validation is
              // opened by saveNetwork so its error is visible, and the
              // toggle keeps working afterwards.
              const expanded = splitDNSOpen[row.id] ?? false;
              const updateEntry = (patch: Partial<AdapterDNSConfig>) => {
                setNetworkDraft(current => {
                  const list = [...(current.adapter_dns ?? adapterDNS)];
                  const next = { ...entry, ...patch };
                  if (next.domains.length === 0 && next.servers.length === 0) {
                    const without = list.filter(item => item.adapter_id !== row.id);
                    return { ...current, adapter_dns: without };
                  }
                  if (entryIndex >= 0) list[entryIndex] = next;
                  else list.push(next);
                  return { ...current, adapter_dns: list };
                });
              };
              const clearEntry = () => {
                setSplitDNSOpen(current => ({ ...current, [row.id]: false }));
                updateEntry({ domains: [], servers: [] });
              };
              return (
                <section className={`settings-split-row${expanded ? " is-open" : ""}${showRowError ? " has-error" : ""}${row.available ? "" : " is-orphan"}`}
                  key={row.id} role="listitem" aria-labelledby={headingId} data-split-dns-id={row.id}>
                  <div className="settings-split-head">
                    <button type="button" className="settings-split-toggle" aria-expanded={expanded}
                      aria-controls={panelId} onClick={() => setSplitDNSOpen(current => ({ ...current, [row.id]: !expanded }))}>
                      <span className="settings-split-icon" aria-hidden="true">
                        {row.kind === "wifi" ? <Wifi size={16} /> : <Router size={16} />}
                      </span>
                      <span className="settings-split-copy">
                        <strong id={headingId}>{row.name}</strong>
                        <small>{row.available
                          ? configured ? text(`匹配 ${entry.domains.length} 个后缀`, `${entry.domains.length} suffix${entry.domains.length === 1 ? "" : "es"} matched`)
                            : partial ? text("只填了一半，补全后才会生效", "Incomplete; fill both lists to activate")
                              : text("未参与分流，使用公共 DNS", "Not split; uses the public DNS")
                          : text("网卡已停用，配置不会生效", "Adapter disabled; this entry is inactive")}</small>
                      </span>
                      <span className="settings-split-state">{showRowError
                        ? <span className="settings-split-badge is-error">{text("待修正", "Needs fixing")}</span>
                        : configured
                          ? <span className="settings-split-badge">{text(`${entry.domains.length} 域名 · ${entry.servers.length} DNS`, `${entry.domains.length} domain${entry.domains.length === 1 ? "" : "s"} · ${entry.servers.length} DNS`)}</span>
                          : partial
                            ? <span className="settings-split-badge is-pending">{text("待补全", "Incomplete")}</span>
                            : null}</span>
                    </button>
                    {!row.available && <Button size="sm" variant="ghost" isDisabled={loading || loadFailed || saving}
                      onPress={clearEntry}>{text("移除", "Remove")}</Button>}
                    <ChevronDown className="settings-split-chevron" size={16} aria-hidden="true" />
                  </div>
                  {expanded && <div className="settings-split-body" id={panelId}>
                    <div className="settings-split-fields">
                      <div>
                        <div className="settings-split-label">
                          <h4>{text("域名后缀", "Suffixes")}</h4>
                          <span>{text("如 corp.local", "e.g. corp.local")}</span>
                        </div>
                        <SettingsAddressList
                          disabled={loading || loadFailed || saving} values={entry.domains} label={text(`${row.name} 域名`, `${row.name} domain`)}
                          addLabel={text("添加域名", "Add domain")} removeLabel={text("删除域名", "Remove domain")}
                          placeholder="corp.local"
                          emptyHint={text("暂无域名后缀", "No domain suffixes")}
                          errors={networkValidationAttempted ? entryErrors.domains : []}
                          onChange={values => updateEntry({ domains: values })} />
                      </div>
                      <div>
                        <div className="settings-split-label">
                          <h4>{text("DNS 地址", "DNS addresses")}</h4>
                          <span>{text("IPv4 / IPv6", "IPv4 / IPv6")}</span>
                        </div>
                        <SettingsAddressList
                          disabled={loading || loadFailed || saving} values={entry.servers} label={text(`${row.name} DNS`, `${row.name} DNS`)}
                          addLabel={text("添加 DNS", "Add DNS")} removeLabel={text("删除 DNS", "Remove DNS")}
                          placeholder="192.168.1.53"
                          emptyHint={text("暂无 DNS 地址", "No DNS servers")}
                          errors={networkValidationAttempted ? entryErrors.servers : []}
                          onChange={values => updateEntry({ servers: values })} />
                      </div>
                    </div>
                    <p className="settings-resolver-note settings-address-hint">
                      {networkValidationAttempted && entryErrors.pairInvalid
                        ? <span className="settings-address-error" aria-live="polite">{text("域名与 DNS 需同时填写才能生效。", "Fill domains and DNS together for this adapter to take effect.")}</span>
                        : text("匹配后缀（含子域名）的查询经这张网卡解析；两个列表都为空时该网卡不参与分流。", "Suffix-matched queries (including subdomains) resolve through this adapter; with both lists empty it stays out of split DNS.")}
                    </p>
                  </div>}
                </section>
              );
            })}
          </div>}
        <SettingRow title={t("settings_dns_egress")} description={t("settings_dns_egress_hint")}>
          <SettingDropdown
            value={networkSettings.dns_egress_mode === "adapter" ? `adapter:${networkSettings.dns_adapter_id ?? ""}` : networkSettings.dns_egress_mode}
            disabled={loading || loadFailed || saving}
            options={[
              { value: "auto", label: t("settings_dns_egress_auto") },
              { value: "system", label: t("settings_dns_egress_system") },
              ...exits.map((adapter) => ({
                  value: `adapter:${adapter.id}`,
                  label: `${t("settings_dns_egress_adapter_prefix")} · ${adapter.name}`,
                })),
            ]}
            onChange={(value) => setNetworkDraft((current) => value.startsWith("adapter:")
              ? { ...current, dns_egress_mode: "adapter", dns_adapter_id: value.slice("adapter:".length) }
              : { ...current, dns_egress_mode: value, dns_adapter_id: "" })}
          />
        </SettingRow>
      </SettingGroup>
      <SettingGroup title={text("本地代理", "Local proxy")}>
        <SettingRow title={t("settings_proxy_port")} description={text(
          "SOCKS5 与 HTTP/HTTPS 监听端口，范围 1–65534",
          "SOCKS5 and HTTP/HTTPS listening ports, range 1–65534.",
        )}>
          <div className="port-controls">
            {(["socks_port", "http_port"] as const).map(key => (
              <div className="settings-port-field" key={key}>
                <Label isInvalid={networkValidationAttempted && Boolean(portErrors[key])}>
                  {key === "socks_port" ? "SOCKS5" : "HTTP"}
                  <Input
                    autoComplete="off"
                    inputMode="numeric"
                    disabled={loading || loadFailed}
                    type="number"
                    min={1}
                    max={65534}
                    step={1}
                    name={key}
                    value={portValues[key]}
                    aria-invalid={networkValidationAttempted && Boolean(portErrors[key])}
                    aria-describedby={networkValidationAttempted && portErrors[key] ? `${key}-error` : undefined}
                    onChange={event => setNetworkDraft(current => ({ ...current, [key]: event.target.value }))} />
                </Label>
                {networkValidationAttempted && portErrors[key] && <span id={`${key}-error`} className="settings-address-error" aria-live="polite">{portErrors[key]}</span>}
              </div>
            ))}
          </div>
        </SettingRow>
        <SettingRow title={t("settings_system_proxy_takeover")} description={t("settings_system_proxy_takeover_hint")}>
          <SettingSwitch
            checked={settings.system_proxy_takeover}
            disabled={loading || loadFailed || saving}
            onChange={(checked) => void patchAndSave(
              { system_proxy_takeover: checked },
              checked
                ? t("settings_system_proxy_takeover_on")
                : t("settings_system_proxy_takeover_off"),
            )}
          />
        </SettingRow>
        <SettingRow title={text("与 Clash 等代理软件联动", "Use with Clash and other proxy clients")} description={text(
          "Clash、sing-box、v2rayN 等保留系统代理与分流规则，节点连接经 HypoMux 分配到多张网卡，两者不再冲突。",
          "Clash, sing-box, v2rayN and others keep the system proxy and rules while their node connections go through HypoMux across your adapters, so the two no longer conflict.",
        )}>
          <Button isDisabled={loading || loadFailed} onPress={() => setProxyChainOpen(true)} variant="secondary" size="sm">{text("配置联动", "Set up")}</Button>
        </SettingRow>
      </SettingGroup>
      <ProxyChainDialog
        open={proxyChainOpen}
        socksPort={settings.socks_port}
        systemProxyTakeover={settings.system_proxy_takeover}
        busy={loading || loadFailed || saving}
        onClose={() => setProxyChainOpen(false)}
        onEnableChainMode={() => patchAndSave({ system_proxy_takeover: false }, t("settings_system_proxy_takeover_off"))}
      />
    </>
  );
}
