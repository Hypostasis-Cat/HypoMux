import type { Preferences } from "./usePreferences";
import { SettingGroup, SettingRow, SettingDropdown, SettingSwitch } from "./Fields";

export function GeneralPreferences({ general }: Pick<Preferences, "general">) {
  const {
    settings, loading, loadFailed, saving, text, patchAndSave, setAutostart,
    setAutoStartEngine, setLocale, t,
  } = general;

  return (
    <>
      <SettingGroup title={text("应用偏好", "App preferences")}>
        <SettingRow title={t("settings_language")} description="">
          <SettingDropdown
            value={settings.language}
            disabled={loading || loadFailed || saving}
            options={[
              { value: "zh", label: t("settings_language_zh") },
              { value: "en", label: t("settings_language_en") },
            ]}
            onChange={(value) => {
              const nextLocale = value as "zh" | "en";
              setLocale(nextLocale);
              void patchAndSave({ language: nextLocale }, t("settings_lang_saved"));
            }}
          />
        </SettingRow>
        <SettingRow title={t("settings_close_behavior")} description={text(
          "关闭界面后，可让后台继续聚合，或同时停止聚合并恢复网络设置。",
          "Keep aggregation running in the background, or stop and restore network settings on close.",
        )}>
          <SettingDropdown
            value={settings.close_to_tray ? "tray" : "exit"}
            disabled={loading || loadFailed || saving}
            options={[
              { value: "tray", label: t("settings_close_to_tray") },
              { value: "exit", label: t("settings_close_to_exit") },
            ]}
            onChange={(value) => patchAndSave({ close_to_tray: value === "tray" })}
          />
        </SettingRow>
        <SettingRow title={text("首页隐藏虚拟网卡", "Hide virtual adapters on Home")} description={text(
          "隐藏 VMware、Hyper-V 等虚拟网卡，保留现有选择。",
          "Hides VMware, Hyper-V and other virtual adapters without changing your selection.",
        )}>
          <SettingSwitch checked={settings.hide_virtual_adapters ?? true} disabled={loading || loadFailed || saving}
            onChange={(checked) => patchAndSave({ hide_virtual_adapters: checked })} />
        </SettingRow>
        <SettingRow title={text("更新渠道", "Update channel")} description={text(
          "预览版可能不稳定。切回正式版不会自动降级。",
          "Preview builds may be unstable. Switching to Stable keeps your installed version.",
        )}>
          <SettingDropdown
            value={settings.update_channel ?? "stable"}
            disabled={loading || saving || loadFailed}
            options={[
              { value: "stable", label: text("正式版", "Stable") },
              { value: "preview", label: text("预览版（Beta / RC）", "Preview (Beta / RC)") },
            ]}
            onChange={(value) => patchAndSave({ update_channel: value as "stable" | "preview" })}
          />
        </SettingRow>
      </SettingGroup>
      <SettingGroup title={text("开机与启动", "Startup")}>
        <SettingRow title={t("settings_autostart")} description={t("settings_autostart_hint")}>
          <SettingSwitch checked={settings.autostart} disabled={loading || loadFailed || saving} onChange={(checked) => setAutostart(checked)} />
        </SettingRow>
        <SettingRow title={t("settings_auto_start_engine")} description={t("settings_auto_start_engine_hint")}>
          <SettingSwitch
            checked={settings.auto_start_engine}
            disabled={loading || loadFailed || saving || !settings.autostart}
            onChange={(checked) => setAutoStartEngine(checked)}
          />
        </SettingRow>
        <SettingRow title={text("开机自动连接 Wi-Fi", "Connect Wi-Fi at startup")} description={text(
          "启动聚合前，等待已选网卡连接 Windows 允许自动连接的 Wi-Fi，最长 2 分钟。",
          "Before starting aggregation, wait up to 2 minutes for selected adapters to join saved Wi-Fi networks that allow auto-connect.",
        )}>
          <SettingSwitch
            checked={settings.auto_connect_wifi ?? false}
            disabled={loading || loadFailed || saving || !settings.autostart || !settings.auto_start_engine}
            onChange={(checked) => patchAndSave({ auto_connect_wifi: checked })}
          />
        </SettingRow>
      </SettingGroup>
    </>
  );
}
