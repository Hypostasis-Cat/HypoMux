import { useEffect, useRef } from "react";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { isDesktopRuntime } from "../platform/runtime";
import { appServices } from "../platform/services";

const noticeKey = "hypomux.close-behavior-notice.v1";

// Only the Agent can tell an upgraded profile from a fresh installation.
// The acknowledgement belongs to this WebView profile, not shared settings.
export function useCloseBehaviorNotice(openSettings: () => void) {
  const { notify } = useAppNotifications();
  const open = useRef(openSettings);
  open.current = openSettings;
  useEffect(() => {
    if (!isDesktopRuntime()) return;
    try {
      if (localStorage.getItem(noticeKey)) return;
    } catch { /* Unavailable WebView storage should not hide a migration notice. */ }
    let active = true;
    void appServices.settings.migrationStatus().then(async status => {
      if (!active || !status.close_behavior_migrated) return;
      const settings = await appServices.settings.get();
      if (!active) return;
      const en = settings.language === "en";
      notify({
        title: en ? "Your previous close setting was kept" : "已沿用旧版关窗设置",
        message: settings.close_to_tray
          ? (en ? "Closing the window keeps aggregation running in the background." : "关闭窗口后，后台继续聚合。可在设置的“常规”页更改。")
          : (en ? "Closing the window stops aggregation and quits HypoMux." : "关闭窗口会停止聚合并退出。可在设置的“常规”页更改。"),
        intent: "info",
        dedupeKey: noticeKey,
        action: { label: en ? "Change in Settings" : "打开设置", onClick: () => open.current() },
      });
      try { localStorage.setItem(noticeKey, "shown"); } catch { /* Retry next time. */ }
    }).catch(() => { /* Keep the notice pending until the Agent is available. */ });
    return () => { active = false; };
  }, [notify]);
}
