import { ConfirmAction } from "../components/ui/ConfirmAction";
import { Button, Spinner } from "@heroui/react";
import { useEffect, useEffectEvent, useLayoutEffect, useRef } from "react";
import { usePageActive } from "../components/shell/PageActivity";
import { overlayOwnsKeyboard } from "../components/shell/useListShortcuts";
import { RefreshCw, Save } from "lucide-react";
import { SettingsNavigation } from "./SettingsNavigation";
import { usePreferences } from "./preferences/usePreferences";
import { GeneralPreferences } from "./preferences/GeneralPreferences";
import { AppearancePreferences } from "./preferences/AppearancePreferences";
import { NetworkPreferences } from "./preferences/NetworkPreferences";
import { AdvancedPreferences } from "./preferences/AdvancedPreferences";
import { ConfigurationPreferences } from "./preferences/ConfigurationPreferences";

const panels = {
  general: GeneralPreferences,
  appearance: AppearancePreferences,
  network: NetworkPreferences,
  advanced: AdvancedPreferences,
  configuration: ConfigurationPreferences,
};

export function SettingsPage({ generalRequest, ...props }: Parameters<typeof usePreferences>[0] & { generalRequest?: number }) {
  const { panel, ...state } = usePreferences(props);
  const {
    settingsPageRef, category, selectCategory, networkDirty, loading, saving, loadFailed,
    setLoadRevision, saveNetwork, t, text, migrationDialogOpen, setMigrationDialogOpen,
    migrationDialog, migrationDisabled, migrationError, runMigrationAction,
  } = panel;
  const Panel = panels[category];
  const active = usePageActive();
  const canSave = !loading && !loadFailed && !saving && networkDirty;
  const reviewing = useRef(false);
  useLayoutEffect(() => {
    // The review button goes away on navigation. Keep the next Tab inside the edited settings.
    if (!reviewing.current) return;
    reviewing.current = false;
    if (active && category === "network") {
      settingsPageRef.current?.querySelector<HTMLElement>('.settings-tabs [role="tab"][aria-selected="true"]')?.focus();
    }
  }, [active, category, settingsPageRef]);
  const saveShortcut = useEffectEvent((event: KeyboardEvent) => {
    if (!event.ctrlKey || event.altKey || event.shiftKey || event.metaKey || event.key.toLowerCase() !== "s" ||
      event.defaultPrevented || event.isComposing || event.keyCode === 229 || overlayOwnsKeyboard()) return;
    event.preventDefault();
    if (canSave && !event.repeat) void saveNetwork();
  });
  useEffect(() => {
    if (!active || category !== "network") return;
    const handle = (event: KeyboardEvent) => saveShortcut(event);
    window.addEventListener("keydown", handle);
    return () => window.removeEventListener("keydown", handle);
  }, [active, category]);
  const styleError = category === "appearance" && !!state.appearance.appearancePersistenceError;
  const styleState = category === "appearance" && state.appearance.persistenceState;
  const status = styleError ? text("外观读写失败，当前更改尚未保存", "Could not load or save appearance")
    : loading ? text("正在读取…", "Loading…")
    : loadFailed ? text("配置未读取", "Settings unavailable")
    : saving ? text("正在保存…", "Saving…")
    : networkDirty ? text("端口与 DNS 有未保存的更改", "Unsaved port and DNS changes")
    : styleState === "loading" ? text("正在读取外观…", "Loading appearance…")
    : styleState === "saving" ? text("正在保存外观…", "Saving appearance…")
    : styleState === "saved" ? text("外观已保存", "Appearance saved")
    : category === "appearance" ? text("外观更改自动保存", "Appearance changes save automatically")
    : text("配置已同步", "Settings synced");
  return (
    <main ref={settingsPageRef} className="settings-page" aria-label={text("设置", "Settings")} aria-busy={loading || saving}>
      <SettingsNavigation category={category} onSelect={selectCategory} generalRequest={generalRequest} networkDirty={networkDirty} text={text}>
        <Panel {...state} />
      </SettingsNavigation>
      <footer className="preference-status" data-dirty={networkDirty} data-error={loadFailed || styleError}
        data-busy={loading || saving || styleState === "saving" || styleState === "loading"}>
        <span role="status"><span key={status} className="motion-inline-swap">{status}</span></span>
        {styleError && <Button size="sm" variant="ghost" onPress={state.appearance.retryPersistence}>
          <RefreshCw size={16} />{text("重试外观", "Retry appearance")}</Button>}
        {networkDirty && category !== "network" && (
          <Button size="sm" variant="ghost" onPress={() => {
            reviewing.current = true;
            selectCategory("network");
          }}>{text("去保存", "Review changes")}</Button>
        )}
        {category === "network" && <Button className="save-network" size="sm" isDisabled={!canSave && !saving} isPending={saving}
          aria-keyshortcuts="Control+s" onPress={() => void saveNetwork()}>
          {saving ? <Spinner aria-hidden="true" size="sm" /> : <Save size={16} />}{text("保存端口与 DNS", "Save ports and DNS")}
        </Button>}
        {loadFailed && <Button size="sm" variant="ghost"
          onPress={() => setLoadRevision(value => value + 1)}><RefreshCw size={16} />{text("重试", "Retry")}</Button>}
      </footer>
      <ConfirmAction isOpen={migrationDialogOpen} disabled={migrationDisabled} pending={saving} error={migrationError}
        variant={migrationDialog === "migrate" ? "primary" : "danger"}
        title={migrationDialog === "migrate"
          ? text("迁移 HypoMux v2.x 配置？", "Migrate HypoMux v2.x settings?")
          : text("回滚旧配置迁移？", "Roll back the legacy migration?")}
        cancelLabel={t("routing_dialog_cancel")}
        confirmLabel={migrationDialog === "migrate"
          ? text("确认迁移", "Confirm migration")
          : text("确认回滚", "Confirm rollback")}
        onCancel={() => setMigrationDialogOpen(false)} onConfirm={runMigrationAction}>
        {migrationDialog === "migrate"
          ? text(
            "将导入网卡选择、端口、运行模式、DNS、DoH、分流规则、WFP 偏好和域名隔离设置。当前新版配置会先备份，旧版文件不会被修改或删除。",
            "Adapter selection, ports, run mode, DNS, DoH, split rules, WFP preferences, and domain-isolation settings will be imported. Current settings are backed up first. Legacy files are left intact.",
          )
          : text(
            "将恢复迁移前的新版配置。若迁移前没有新版配置，则恢复默认值。旧版文件不会被修改或删除。",
            "Settings from before migration will be restored. If no new configuration existed, defaults are restored. Legacy files are left intact.",
          )}
      </ConfirmAction>
    </main>
  );
}
