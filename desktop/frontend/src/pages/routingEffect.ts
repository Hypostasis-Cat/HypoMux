import type { RoutingSnapshot } from "../platform/services";

export type RoutingApplyState =
  | "published"
  | "saved"
  | "restart_required"
  | "next_tun_start"
  | "inactive_mode";

export const routingApplyState = (
  snapshot: Pick<RoutingSnapshot, "restart_required" | "published">,
  phase: string,
  mode: string,
): RoutingApplyState => {
  if (mode !== "tun") return "inactive_mode";
  if (phase !== "running" && phase !== "degraded") return "next_tun_start";
  if (snapshot.restart_required) return "restart_required";
  return snapshot.published ? "published" : "saved";
};

export function remoteRestartMessage(text: (zh: string, en: string) => string) {
  return text("多路径规则已保存。请重新启动 TUN 使更改生效。", "Multipath rules saved. Restart TUN to apply the changes.");
}

// A successful file replacement is observable. sing-box does not acknowledge
// adoption of each revision, so neither entry point should promise it.
export function routingFeedback(
  snapshot: RoutingSnapshot,
  phase: string,
  mode: string,
  text: (zh: string, en: string) => string,
) {
  if (snapshot.restart_required && snapshot.restart_reason === "remote_exit") {
    return { message: remoteRestartMessage(text), intent: "warning" as const };
  }
  switch (routingApplyState(snapshot, phase, mode)) {
    case "published":
      return {
        message: text("规则文件已发布。TUN 加载后会用于新连接，已有连接保持原路径。", "Rule files published. New connections use them once TUN loads the changes. Existing connections keep their paths."),
        intent: "success" as const,
      };
    case "restart_required":
      return {
        message: snapshot.restart_reason === "enable_fakeip"
          ? text("规则已保存。请重启聚合以启用域名分流所需的 DNS 配置。", "Rules saved. Restart aggregation to enable the DNS configuration required for domain routing.")
          : text("规则已保存。请重启聚合以完整加载这项更改。", "Rules saved. Restart aggregation to load this change completely."),
        intent: "warning" as const,
      };
    case "inactive_mode":
      return {
        message: text("规则已保存。分流仅用于 TUN 模式，当前系统代理流量不会切换出口。", "Rules saved for TUN mode. Current system-proxy traffic will not switch egress."),
        intent: "info" as const,
      };
    case "saved":
      return {
        message: text("规则已保存，尚未发布到当前 TUN。重启聚合即可重新加载。", "Rules saved. Restart aggregation to publish them to TUN."),
        intent: "warning" as const,
      };
    case "next_tun_start":
      return {
        message: text("规则已保存，将在下次启动 TUN 模式时生效。", "Rules saved. They will take effect the next time TUN mode starts."),
        intent: "info" as const,
      };
  }
}
