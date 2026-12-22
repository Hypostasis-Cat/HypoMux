import { Button } from "@heroui/react";
import { RefreshCw } from "lucide-react";
import { ConfirmAction } from "../../components/ui/ConfirmAction";
import type { Preferences } from "./usePreferences";
import { SettingGroup, SettingRow, SettingDropdown, SettingSwitch } from "./Fields";

export function AdvancedPreferences({ advanced }: Pick<Preferences, "advanced">) {
  const {
    settings, pendingRemoval, setPendingRemoval, loading, loadFailed, saving, wfpStatus, text,
    unavailableLinks, defaultOutbound, defaultOutboundOptions, defaultOutboundUnavailable,
    patchAndSave, inspectWfp, forgetLink, t, onOpenBlockedDomains,
  } = advanced;

  return (
    <>
      <SettingGroup title={text("全局规则", "Global routing")}>
        <SettingRow
          title={text("全局默认规则", "Global default rule")}
          description={defaultOutboundUnavailable
            ? text("已保存的网卡未启用或不可用，请重新选择，否则 TUN 无法启动。", "The saved adapter is disabled or unavailable. Choose another exit before starting TUN.")
            : text("未命中手动分流规则或规则集的流量使用此出口。仅对 TUN 模式生效，自动保存后下次启动 TUN 应用。", "Traffic that matches no manual rule or rule set uses this exit. Applies in TUN mode the next time TUN starts; saves automatically.")}
        >
          <SettingDropdown value={defaultOutbound} options={defaultOutboundOptions}
            disabled={loading || loadFailed || saving}
            onChange={value => void patchAndSave({ default_outbound: value }, text("全局默认规则已保存，下次启动 TUN 生效", "Global default rule saved; applies the next time TUN starts"))} />
        </SettingRow>
      </SettingGroup>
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
        <SettingRow title={t("settings_wfp_repair")} description={wfpStatus || t("settings_wfp_repair_unknown")}>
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
      <SettingGroup title={text("本地自动化", "Local automation")}>
        <SettingRow title={text("允许外部工具连接", "Allow external tools")}
          description={text(
            "CLI 和独立的 MCP 工具可读取脱敏状态。CLI 启停聚合或调整调度时，需要你逐次确认。关闭后会取消待确认请求。",
            "The CLI and optional MCP tool can read a limited status summary. CLI changes require your approval each time. Turning this off cancels pending requests.",
          )}>
          <SettingSwitch checked={!settings.disable_external_control} disabled={loading || loadFailed || saving}
            onChange={checked => void patchAndSave({ disable_external_control: !checked })} />
        </SettingRow>
      </SettingGroup>
      <SettingGroup title={text("缓存", "Cache")}>
        <SettingRow
          title={text("FakeIP 与规则集缓存", "FakeIP and rule-set cache")}
          description={text(
            "已自动启用持久化缓存，保留 FakeIP 映射；远程规则集接入后也可复用。缓存位于配置目录下的 cache/sing-box.db，不随 TUN 重启清除。",
            "Persistent caching is enabled automatically for FakeIP mappings and future remote rule sets. Stored at cache/sing-box.db inside the configuration directory and retained across TUN restarts.",
          )}
        >
          <span>{text("已启用", "Enabled")}</span>
        </SettingRow>
      </SettingGroup>
    </>
  );
}
