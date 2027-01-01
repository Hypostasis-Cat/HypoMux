import type { TCPPathStatus } from "../../platform/contracts";
import type { AdapterHealth, HomeAdapter } from "../../state/useEngineState";

type Notice = {
  family?: "IPv4" | "IPv6";
  health: AdapterHealth;
  label: string;
  shortLabel: string;
  detail: string;
  countdown: boolean;
};

// An expired deadline allows the next natural request to test the path.
// Only a new sample can confirm that it recovered.
export function linkNotices(a: HomeAdapter, en: boolean, now: number): Notice[] {
  const notices: Notice[] = [];
  const add = (family: Notice["family"], state?: string, retryAt?: string, tcp?: TCPPathStatus) => {
    const binding = state === "cooldown" || state === "probing";
    const phase = binding ? (state === "cooldown" ? "paused" : "probing") : tcp?.phase;
    if (phase !== "limited" && phase !== "paused" && phase !== "probing") return;
    const until = Date.parse((binding ? retryAt : tcp?.retry_at) ?? "");
    const seconds = until > 0 ? Math.max(0, Math.ceil((until - now) / 1000)) : undefined;
    const countdown = phase === "paused" && !!seconds;
    const waiting = phase === "probing" || (phase === "paused" && seconds === 0);
    const scope = family ? family + (binding ? " " : " TCP ") : "";
    const compact = waiting ? (en ? "Retry" : "待试连") : phase === "limited" ? (en ? "Limited" : "限并发")
      : en ? "Paused" : "暂缓";
    const shortLabel = (family ? family + " " : "") + compact;
    const status = waiting ? (en ? "Awaiting retry" : "等待试连")
      : phase === "limited" ? (en ? "Limited" : "限制并发")
      : binding && family ? (en ? "Cooling down" : "暂不可用")
      : en ? "New connections paused" : "暂缓新连接";
    const reason = binding ? "" : tcp?.reason === "connect_timeout"
      ? (en ? "Connections to multiple destinations timed out" : "连接多个目标超时")
      : tcp?.reason === "unreachable" ? (en ? "Multiple destinations unreachable" : "多个目标不可达") : "";
    const next = countdown ? (en ? `Retry in about ${seconds}s` : `约 ${seconds} 秒后可重试`)
      : waiting ? (en ? "Waiting for a new connection" : "下次有新连接时验证")
      : phase === "limited" ? (en ? "Existing transfers continue" : "已有连接继续传输") : "";
    notices.push({ family, shortLabel, label: scope + status, health: waiting ? "probing" : "cooldown",
      detail: [reason, next].filter(Boolean).join(" · "), countdown });
  };
  if (a.health === "failed") return notices;
  add(undefined, a.health, a.retryAt);
  if (a.address) add("IPv4", a.ipv4Health, a.ipv4RetryAt, a.ipv4TCP);
  if (a.source_ipv6) add("IPv6", a.ipv6Health, a.ipv6RetryAt, a.ipv6TCP);
  return notices;
}
