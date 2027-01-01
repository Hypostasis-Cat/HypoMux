import { useEffect, useRef } from "react";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { useI18n } from "../i18n/i18n";
import { designPreviewEnabled } from "./enabled";

// Drive the same queue and renderers as the desktop app, without calling any services.
export default function NotificationPreview() {
  const { notify } = useAppNotifications();
  const en = useI18n().locale === "en";
  const shown = useRef(false);
  useEffect(() => {
    const fixture = new URLSearchParams(location.search).get("notification");
    if (!designPreviewEnabled() || shown.current || !fixture) return;
    shown.current = true;
    const connected = () => notify({
      title: en ? "Aggregation started" : "聚合已启动",
      message: en ? "Ethernet and Wi-Fi are active." : "以太网和 Wi-Fi 已加入聚合。",
      intent: "success",
    });
    if (fixture === "success") return connected();
    if (fixture === "queue" || fixture === "toast") {
      notify({ title: en ? "Adapters refreshed" : "网卡列表已刷新",
        message: en ? "Two adapters found." : "发现 2 张可用网卡。", timeout: 0 });
      notify({ title: en ? "Wi-Fi signal is weak" : "Wi-Fi 信号偏弱",
        message: en ? "New connections will prefer Ethernet." : "新连接将优先使用以太网。", intent: "warning" });
      notify({ title: en ? "Rules saved" : "分流规则已保存", intent: "success", timeout: 0 });
      return;
    }
    const error = {
      title: en ? "Operation incomplete" : "操作未完成",
      message: "stage=tun_data_path endpoint=http://www.msftconnecttest.com/connecttest.txt, outbound=windows-tun: curl: (28) Resolving timed out after 4007 milliseconds",
      intent: "error",
      action: { label: en ? "Retry" : "重试", onClick: connected },
      dedupeKey: "visual-qa:error",
    } as const;
    notify(error);
    if (fixture === "repeat") notify(error);
  }, [en, notify]);
  return null;
}
