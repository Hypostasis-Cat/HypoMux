import {
  Button, Dialog, DialogActions, DialogBody, DialogContent, DialogSurface, DialogTitle, DialogTrigger,
} from "@fluentui/react-components";
import { ArrowSync20Regular, Save20Regular } from "@fluentui/react-icons";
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

export function SettingsPage(props: Parameters<typeof usePreferences>[0]) {
  const { panel, ...state } = usePreferences(props);
  const {
    settingsPageRef, category, selectCategory, networkDirty, loading, saving, loadFailed,
    setLoadRevision, saveNetwork, t, text, migrationDialogOpen, setMigrationDialogOpen,
    migrationDialog, runMigrationAction,
  } = panel;
  const Panel = panels[category];
  const status = loading ? text("正在读取…", "Loading…")
    : loadFailed ? text("配置未读取", "Settings unavailable")
    : saving ? text("正在保存…", "Saving…")
    : networkDirty ? text("端口与 DNS 有未保存的更改", "Unsaved port and DNS changes")
    : text("配置已同步", "Settings synced");
  return (
    <main ref={settingsPageRef} className="settings-page" aria-label={text("设置", "Settings")} aria-busy={loading || saving}>
      <SettingsNavigation category={category} onSelect={selectCategory} networkDirty={networkDirty} text={text} />
      <div role="tabpanel" id="settings-category-panel" className="settings-category-panel" tabIndex={0}
        aria-labelledby={`settings-tab-${category}`}>
        <div className="preference-content" key={category}>
          <Panel {...state} />
        </div>
      </div>
      <footer className="preference-status" data-dirty={networkDirty} data-error={loadFailed}>
        <span role="status" key={status} className="motion-inline-swap">{status}</span>
        {networkDirty && category !== "network" && (
          <Button size="small" appearance="subtle" onClick={() => selectCategory("network")}>{text("去保存", "Review changes")}</Button>
        )}
        {category === "network" && <Button appearance="primary" icon={<Save20Regular />} disabled={loading || loadFailed || saving || !networkDirty}
          onClick={() => void saveNetwork()}>{saving ? text("正在保存…", "Saving…") : text("保存端口与 DNS", "Save ports and DNS")}</Button>}
        {loadFailed && <Button size="small" appearance="subtle" icon={<ArrowSync20Regular />}
          onClick={() => setLoadRevision(value => value + 1)}>{text("重试", "Retry")}</Button>}
      </footer>
      <Dialog open={migrationDialogOpen} onOpenChange={(_, data) => !data.open && setMigrationDialogOpen(false)}>
        <DialogSurface>
          <DialogBody>
            <DialogTitle>{migrationDialog === "migrate"
              ? text("迁移 HypoMux v2.x 配置？", "Migrate HypoMux v2.x settings?")
              : text("回滚旧配置迁移？", "Roll back the legacy migration?")}</DialogTitle>
            <DialogContent>
              {migrationDialog === "migrate"
                ? text(
                  "将导入网卡选择、端口、运行模式、DNS、DoH、分流规则、WFP 偏好和域名隔离设置。当前新版配置会先备份，旧版文件不会被修改或删除。",
                  "Adapter selection, ports, run mode, DNS, DoH, split rules, WFP preferences, and domain-isolation settings will be imported. Current settings are backed up first; legacy files are never modified or deleted.",
                )
                : text(
                  "将恢复迁移前的新版配置；若迁移前没有新版配置，则恢复默认值。旧版文件不会被修改或删除。",
                  "Settings from before migration will be restored. If no new configuration existed, defaults are restored. Legacy files are never modified or deleted.",
                )}
            </DialogContent>
            <DialogActions>
              <DialogTrigger disableButtonEnhancement><Button>{t("routing_dialog_cancel")}</Button></DialogTrigger>
              <Button appearance="primary" disabled={saving} onClick={runMigrationAction}>
                {migrationDialog === "migrate"
                  ? text("确认迁移", "Confirm migration")
                  : text("确认回滚", "Confirm rollback")}
              </Button>
            </DialogActions>
          </DialogBody>
        </DialogSurface>
      </Dialog>
    </main>
  );
}
