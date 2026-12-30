import "./notification.css";
import { Toast } from "@heroui/react";
import { Network } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { useI18n } from "../i18n/i18n";
import { designPreviewEnabled } from "./enabled";

// Keep these interactive examples isolated from live notifications and desktop services.
function ToastExample() {
  const en = useI18n().locale === "en";
  const [queue] = useState(() => new Toast.Queue({ maxVisibleToasts: 3 }));

  useEffect(() => {
    const persistent = { timeout: 0 };
    let finish: number;
    const start = window.setTimeout(() => {
      queue.add({
        title: en ? "Two adapters found" : "发现 2 张可用网卡",
        description: en ? "Ethernet and Wi-Fi" : "以太网和 Wi-Fi",
        variant: "accent",
        indicator: <Network size={16} color="var(--symbol-blue)" aria-hidden="true" />,
      }, persistent);
      queue.add({
        title: en ? "Wi-Fi signal is weak" : "Wi-Fi 信号偏弱",
        description: en ? "Ethernet will carry more traffic." : "已优先使用以太网传输。",
        variant: "warning",
      }, persistent);
      const pending = {
        title: en ? "Connecting…" : "正在连接…",
        description: en ? "Checking both links" : "正在检查两条链路",
        isLoading: true,
      };
      const key = queue.add(pending, persistent);
      function connect() {
        finish = window.setTimeout(() => {
          queue.update(key, {
            title: en ? "Connected" : "连接成功",
            description: en ? "Both links are active." : "两条链路已加入聚合。",
            variant: "success",
            actionProps: {
              children: en ? "Replay" : "重播",
              size: "sm",
              variant: "secondary",
              onPress: () => { if (queue.update(key, pending)) connect(); },
            },
          });
        }, 2300);
      }
      connect();
    }, 450);

    return () => {
      window.clearTimeout(start);
      window.clearTimeout(finish);
      queue.destroy();
    };
  }, [en, queue]);

  return <Toast.Provider placement="top" queue={queue} aria-label={en ? "Sample notifications" : "通知预览"} />;
}

function IslandExamples() {
  const { notify } = useAppNotifications();
  const shown = useRef(false);

  useEffect(() => {
    const fixture = new URLSearchParams(window.location.search).get("notification");
    if (shown.current || !fixture) return;
    shown.current = true;
    if (fixture === "success") {
      notify({
        title: "加速已启动",
        message: "2 条链路已加入系统代理加速。",
        intent: "success",
        dedupeKey: "visual-qa:success",
      });
      return;
    }
    if (fixture === "queue") {
      notify({ title: "网卡已重新扫描", message: "发现 2 张可用网卡。", intent: "info", timeout: 0, dedupeKey: "visual-qa:queue-info" });
      notify({ title: "规则已保存", message: "分流规则已立即生效。", intent: "success", timeout: 0, dedupeKey: "visual-qa:queue-success" });
      notify({ title: "WLAN 信号较弱", message: "该链路的权重已临时降低。", intent: "warning", timeout: 0, dedupeKey: "visual-qa:queue-warning" });
      return;
    }
    notify({
      title: "操作未完成",
      message: "stage=tun_data_path endpoint=http://www.msftconnecttest.com/connecttest.txt, outbound=windows-tun: curl: (28) Resolving timed out after 4007 milliseconds",
      intent: "error",
      action: { label: "重试", onClick: () => undefined },
      dedupeKey: "visual-qa:error",
    });
  }, [notify]);

  return null;
}

export default function NotificationPreview() {
  const { locale } = useI18n();
  if (designPreviewEnabled() && new URLSearchParams(location.search).get("notification") === "toast") {
    return <ToastExample key={locale} />;
  }
  return <IslandExamples />;
}
