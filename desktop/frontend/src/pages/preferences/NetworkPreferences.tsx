import { Button, Input, Label } from "@heroui/react";
import { ProxyChainDialog } from "../../components/ProxyChainDialog";
import { SettingsAddressList } from "../SettingsAddressList";
import type { Preferences } from "./usePreferences";
import { SettingGroup, SettingRow, SettingDropdown, SettingSwitch } from "./Fields";

export function NetworkPreferences({ network }: Pick<Preferences, "network">) {
  const {
    settings, setNetworkDraft, networkValidationAttempted, networkSettings, dnsServers,
    dohServers, dotServers, loading, loadFailed, saving, proxyChainOpen, setProxyChainOpen,
    text, exits, portValues, portErrors, dnsErrors, dohErrors, customDoHMissing, dotErrors,
    customDoTMissing, patchAndSave, t,
  } = network;

  return (
    <>
      <SettingGroup title={text("DNS 解析", "DNS resolution")}>
        <SettingRow title={text("DNS 解析策略", "DNS resolution policy")} description={networkSettings.dns_policy === "dot"
          ? text("使用下方 DoT 列表，校验服务器证书，失败时不回退明文 DNS。", "Use the DoT list below with certificate verification and no plaintext DNS fallback.")
          : networkSettings.dns_policy === "custom"
            ? text("使用下方 DoH 列表，失败时不回退 DNS。", "Use the DoH list below without DNS fallback.")
          : networkSettings.dns_policy === "off"
            ? text("使用传统 DNS，按优先级依次尝试。", "Try traditional DNS servers in priority order.")
            : networkSettings.dns_policy === "auto"
              ? text("优先 DoH，列表为空时使用内置服务。失败后回退传统 DNS。纯 IPv6 网络可能先用传统 DNS。", "Try DoH, then traditional DNS. An empty DoH list uses built-in providers. IPv6-only links may try traditional DNS first.")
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
        <SettingRow title={text("加密 DNS 查询模式", "Encrypted DNS query mode")} description={
          networkSettings.dns_policy === "off" ? text("当前只使用传统 DNS。", "The current policy uses traditional DNS only.")
          : networkSettings.dns_sequential
            ? text("从首选服务器开始，失败或超时才尝试下一项。", "Start with the first server. Try the next only on failure or timeout.")
            : text("按顺序每组最多同时查询两个端点，使用最先成功的结果。", "Try up to two endpoints at a time in list order. The first successful reply wins.")
        }>
          <SettingDropdown value={networkSettings.dns_sequential ? "sequential" : "race"}
            disabled={loading || loadFailed || saving || networkSettings.dns_policy === "off"}
            options={[
              { value: "race", label: text("并发择优", "Parallel") },
              { value: "sequential", label: text("按顺序尝试", "In order") },
            ]}
            onChange={value => setNetworkDraft(current => ({ ...current, dns_sequential: value === "sequential" }))} />
        </SettingRow>
        <SettingRow title={text("自定义 DNS 优先", "Prefer custom DNS")} description={
          networkSettings.dns_custom_first
            ? text("传统 DNS 先查手填地址，再查网卡提供的地址，最后尝试内置备用地址。", "Traditional DNS tries your list, then adapter DNS, then built-in backups.")
            : text("传统 DNS 先查网卡提供的地址，再查手填地址，最后尝试内置备用地址。", "Traditional DNS tries adapter DNS, then your list, then built-in backups.")
        }>
          <SettingSwitch checked={networkSettings.dns_custom_first} disabled={loading || loadFailed || saving}
            onChange={value => setNetworkDraft(current => ({ ...current, dns_custom_first: value }))} />
        </SettingRow>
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
      <SettingGroup title={text("DNS 服务器", "DNS servers")}>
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
              : text("拖动手柄或用上下箭头调整顺序，首项优先。", "Drag the handle or use the arrows to reorder. The first entry takes priority.")}</div>
          </section>
          <section className="settings-resolver-card settings-custom-doh" aria-labelledby="settings-doh-list-title">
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
          </section>
          <section className="settings-resolver-card settings-custom-dot" aria-labelledby="settings-dot-list-title">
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
          </section>
        </div>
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
