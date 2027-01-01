import { Button, Spinner } from "@heroui/react";
import { useId } from "react";
import { RefreshCw } from "lucide-react";
import { EgressIcon } from "../../components/EgressIcon";
import { Choice } from "../../components/ui/Choice";
import { ServiceMessage } from "../../components/ui/ServiceMessage";
import { ConfirmAction } from "../../components/ui/ConfirmAction";
import { IconAction } from "../../components/ui/IconAction";
import { Notice } from "../../components/ui/Notice";
import { isRemoteExit } from "../../state/multipath";
import { allowsProxy, proxyEndpoint, proxyOutbound, proxyType } from "../routing/proxies";
import type { Preferences } from "./usePreferences";
import { AutomationPreferences } from "./AutomationPreferences";
import { SettingGroup, SettingRow, SettingDropdown, SettingSwitch } from "./Fields";

function GlobalDefaultRule({ advanced }: Pick<Preferences, "advanced">) {
  const {
    settings, loading, loadFailed, saving, text, defaultOutbound, defaultProxy, defaultOutboundOptions,
    defaultOutboundUnavailable, gatewayCatalog, refreshGatewayExits, patchAndSave,
  } = advanced;
  const descriptionId = useId();
  const noteId = useId();
  const title = text("全局默认规则", "Global default rule");
  const proxyTitle = text("默认代理服务器", "Default proxy server");
  const proxies = gatewayCatalog?.proxies ?? [];
  const proxyUnavailable = !!defaultProxy && !!gatewayCatalog && !proxies.some(p => p.id === defaultProxy);
  const proxyHint = settings.local_policy?.only_apps
    ? text("使用默认代理前，请先关闭仅应用聚合。", "Turn off app-list-only routing to use a default proxy.")
    : !allowsProxy(defaultOutbound)
      ? text("请选择聚合、直连或网卡出口后再设置代理。", "Choose aggregation, direct or an adapter to use a proxy.")
      : !proxies.length && gatewayCatalog && !defaultProxy
        ? text("可在「分流规则 → 代理服务器」添加本机或局域网代理。", "Add a local or LAN proxy under Routing → Proxy servers.")
        : text("通过上方出口连接代理。代理不可用或不支持 UDP 时，相应连接会被拒绝。", "Reach the proxy through the selected exit. Connections fail if the proxy is unavailable or the protocol is unsupported.");
  const save = (base: string, proxy: string) => void patchAndSave(
    { default_outbound: proxyOutbound(base, proxy) },
    text("全局默认规则已保存，下次启动 TUN 生效", "Global default rule saved. Applies the next time TUN starts."),
  );
  const remote = isRemoteExit(defaultOutbound);
  const cloud = gatewayCatalog?.exits.some(item => item.target === "dual");
  const reading = gatewayCatalog === undefined;
  const failed = gatewayCatalog === null;
  const restricted = settings.local_policy?.only_apps && (cloud || remote);
  const unavailable = defaultOutboundUnavailable && (!remote || !!gatewayCatalog);
  const placeholder = reading ? text("正在读取出口…", "Reading exits…")
    : failed ? text("无法读取云端出口", "Cloud exits not loaded")
    : text("云端出口不可用", "Cloud exit unavailable");
  const note = !remote && unavailable
    ? text("已保存的网卡未启用或不可用，请重新选择，否则 TUN 无法启动。", "The saved adapter is disabled or unavailable. Choose another exit before starting TUN.")
    : failed ? text("无法读取云端出口。请刷新出口列表重试。", "Could not load cloud exits. Refresh the exit list to try again.")
    : restricted ? text("使用云端出口前请关闭本地聚合的应用名单限制。", "Disable app-list-only routing to use a cloud exit.")
    : unavailable ? text("已保存的云端出口不可用。请检查网关，或重新选择出口后再启动 TUN。",
      "The saved cloud exit is unavailable. Check the gateway or choose another exit before starting TUN.")
    : cloud ? text("云端出口保留本地 DNS 和系统例外，仅允许公网 TCP / UDP 端口 80、443 和 1024–65535。连接失败时不会直连。",
      "Cloud exits keep local DNS and system exceptions. Only public TCP and UDP ports 80, 443 and 1024–65535 are allowed, with no direct fallback.")
    : undefined;
  return (
    <SettingGroup title={text("全局规则", "Global routing")}>
      <SettingRow title={title} description={<span id={descriptionId}>{text(
        "未命中手动分流规则或规则集的流量使用此出口。自动保存，下次启动 TUN 生效。",
        "Traffic that matches no manual rule or rule set uses this exit. Saves automatically and applies the next time TUN starts.",
      )}</span>}>
        <Choice className="settings-dropdown global-exit-picker" label={title}
          descriptionId={note ? `${descriptionId} ${noteId}` : descriptionId}
          items={defaultOutboundOptions.map(({ value: id, label }) => ({ id, label, disabled: !!defaultProxy && !allowsProxy(id) }))}
          value={defaultOutbound} placeholder={placeholder} icon={<EgressIcon outbound={defaultOutbound} />}
          invalid={unavailable} disabled={loading || loadFailed || saving}
          onChange={value => save(value, defaultProxy)} />
        <IconAction label={text("刷新出口列表", "Refresh exit list")} onPress={refreshGatewayExits}
          isDisabled={loading || loadFailed || saving} isPending={reading}>
          {reading ? <Spinner aria-hidden="true" size="sm" /> : <RefreshCw size={16} />}
        </IconAction>
      </SettingRow>
      <SettingRow title={proxyTitle} description={proxyHint}>
        <Choice className="settings-dropdown global-exit-picker" label={proxyTitle}
          items={[{ id: "none", label: text("不使用代理", "No proxy") },
            ...proxies.map(p => ({ id: p.id, label: p.name, description: proxyType(p) + " · " + proxyEndpoint(p) }))]}
          value={defaultProxy || "none"} invalid={proxyUnavailable}
          placeholder={reading ? text("正在读取代理…", "Loading proxies…") : text("代理不可用", "Proxy unavailable")}
          disabled={loading || loadFailed || saving || !allowsProxy(defaultOutbound) ||
            (!defaultProxy && (!proxies.length || !!settings.local_policy?.only_apps))}
          onChange={id => save(defaultOutbound, id)} />
      </SettingRow>
      <Notice visible={!!note} className="global-exit-note" intent={failed || unavailable || restricted ? "warning" : "info"}>
        <span id={noteId}>{note}</span>
      </Notice>
    </SettingGroup>
  );
}

export function AdvancedPreferences({ advanced }: Pick<Preferences, "advanced">) {
  const {
    settings, pendingRemoval, setPendingRemoval, loading, loadFailed, saving, wfpStatus, text,
    unavailableLinks, patchAndSave, inspectWfp, forgetLink, t, onOpenBlockedDomains,
  } = advanced;
  return (
    <>
      <GlobalDefaultRule advanced={advanced} />
      {unavailableLinks.length > 0 && <SettingGroup title={text("暂时离线的出口", "Offline exits")}>
        {unavailableLinks.map(id => (
          <SettingRow key={id} title={id}
            description={text("设备重新连接后会沿用已保存的配置。", "Saved preferences will apply when this device reconnects.")}>
            <Button size="sm" variant="secondary" isDisabled={loading || loadFailed || saving}
              aria-label={text(`移除出口 ${id}`, `Remove exit ${id}`)} onPress={() => setPendingRemoval({ id })}>
              {text("移除", "Remove")}
            </Button>
          </SettingRow>
        ))}
      </SettingGroup>}
      <ConfirmAction isOpen={!!pendingRemoval} title={text("移除离线出口？", "Remove offline exit?")}
        disabled={loading || loadFailed || !pendingRemoval || !unavailableLinks.includes(pendingRemoval.id)}
        pending={saving} error={pendingRemoval?.error}
        cancelLabel={text("取消", "Cancel")} confirmLabel={text("确认移除", "Confirm removal")}
        onCancel={() => setPendingRemoval(undefined)} onConfirm={() => { if (pendingRemoval) void forgetLink(pendingRemoval.id); }}>
        {text(
          `将清除 ${pendingRemoval?.id} 的聚合选择、权重和出口权限。`,
          `This clears pool membership, weight and egress permission for ${pendingRemoval?.id}.`,
        )}
      </ConfirmAction>
      <SettingGroup title={text("TUN 与兼容性", "TUN and compatibility")}>
        <SettingRow
          title={text("TUN 协议栈", "TUN stack")}
          description={text(
            "System 使用系统协议栈；Mixed 使用系统 TCP + gVisor UDP；gVisor 使用完整用户态协议栈。遇到兼容性问题时可切换尝试，保存后下次启动 TUN 生效。",
            "System uses the OS stack; Mixed uses system TCP + gVisor UDP; gVisor uses a full userspace stack. Try another stack for compatibility issues. Applies the next time TUN starts.",
          )}
        >
          <SettingDropdown
            value={settings.tun_stack || "system"}
            disabled={loading || loadFailed || saving}
            options={[
              { value: "system", label: text("System（默认）", "System (default)") },
              { value: "mixed", label: text("Mixed（混合）", "Mixed (hybrid)") },
              { value: "gvisor", label: text("gVisor（用户态）", "gVisor (userspace)") },
            ]}
            onChange={(value) => void patchAndSave(
              { tun_stack: value },
              text("TUN 协议栈已保存，下次启动 TUN 生效", "TUN stack saved; applies the next time TUN starts"),
            )}
          />
        </SettingRow>
        <SettingRow
          title={t("settings_force_tun")}
          description={t("settings_force_tun_hint")}
          danger
        >
          <SettingSwitch checked={settings.force_tun_connectivity_bypass} disabled={loading || loadFailed || saving} onChange={(checked) => patchAndSave({ force_tun_connectivity_bypass: checked })} />
        </SettingRow>
        <SettingRow title={t("settings_wfp_strict_route")} description={t("settings_wfp_strict_route_hint")}>
          <SettingSwitch checked={settings.strict_route} disabled={loading || loadFailed || saving} onChange={(checked) => patchAndSave({ strict_route: checked })} />
        </SettingRow>
        <SettingRow title={t("settings_wfp_repair")} description={wfpStatus
          ? <ServiceMessage message={wfpStatus} fallback="WFP verification failed. Check the Core service and try the repair again." />
          : t("settings_wfp_repair_unknown")}>
          <Button isDisabled={loading || loadFailed || saving} onPress={inspectWfp} variant="secondary" size="sm"><RefreshCw size={17} />{t("settings_wfp_repair_button")}</Button>
        </SettingRow>
      </SettingGroup>
      <SettingGroup title={text("域名分流", "Domain routing")}>
        <SettingRow title={t("blocked_enable")} description={t("blocked_enable_hint")}>
          <SettingSwitch checked={settings.blocked_domain_bypass} disabled={loading || loadFailed || saving} onChange={(checked) => patchAndSave({ blocked_domain_bypass: checked })} />
        </SettingRow>
        <SettingRow title={t("blocked_expiry_toggle")} description={t("blocked_expiry_hint")}>
          <SettingSwitch checked={settings.blocked_domain_expiry} disabled={loading || loadFailed || saving} onChange={(checked) => patchAndSave({ blocked_domain_expiry: checked })} />
        </SettingRow>
        <SettingRow title={t("settings_blocked_domains_manage")} description={t("settings_blocked_domains_manage_hint")}>
          <Button onPress={onOpenBlockedDomains} variant="secondary" size="sm">{t("settings_blocked_domains_open")}</Button>
        </SettingRow>
      </SettingGroup>
      <AutomationPreferences {...{ settings, loading, loadFailed, saving, text, patchAndSave }} />
      <SettingGroup title={text("缓存", "Cache")}>
        <SettingRow
          title={text("FakeIP 与规则集缓存", "FakeIP and rule-set cache")}
          description={text(
            "Core 在 %ProgramData%\\HypoMuxCoreRuntime 中为每个 Windows 用户单独保存 FakeIP 映射。重启 TUN 后仍可使用。",
            "Core stores FakeIP mappings separately for each Windows user in %ProgramData%\\HypoMuxCoreRuntime. They persist across TUN restarts.",
          )}
        >
          <span>{text("已启用", "Enabled")}</span>
        </SettingRow>
      </SettingGroup>
    </>
  );
}
