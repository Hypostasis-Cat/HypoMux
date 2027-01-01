import { Hint } from "../ui/Hint";
import { Chip } from "@heroui/react";
import { CircleAlert, CircleCheck, Clock, TriangleAlert } from "lucide-react";
import type { AdapterHealth } from "../../state/useEngineState";
import { useI18n } from "../../i18n/i18n";

export function NetworkHealthBadge({ health, label, hint }: { health: AdapterHealth; label?: string; hint?: string }) {
  const { locale } = useI18n();
  const labels: Record<AdapterHealth, string> = locale === "en" ? {
    idle: "Not checked",
    healthy: "Available",
    unstable: "Unstable",
    cooldown: "New connections paused",
    probing: "Probing",
    failed: "Unavailable",
  } : {
    idle: "未体检",
    healthy: "可用",
    unstable: "不稳定",
    cooldown: "暂缓新连接",
    probing: "探测中",
    failed: "不可用",
  };
  const Icon = health === "failed" ? CircleAlert
    : health === "cooldown" || health === "unstable" ? TriangleAlert
    : health === "probing" || health === "idle" ? Clock : CircleCheck;
  const color = health === "healthy" ? "success" : health === "failed" ? "danger"
    : health === "unstable" || health === "cooldown" ? "warning" : "default";
  const badge = <Chip className="health-badge" variant="soft" size="sm" color={color}>
    <Icon size={14} />{label ?? labels[health]}
  </Chip>;
  return hint ? <Hint content={hint}>{badge}</Hint> : badge;
}
