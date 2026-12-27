import type { Outbound, RoutingRule } from "../platform/services";

export const isRemoteExit = (id: string) => id.startsWith("remote_");
export const validExitID = (id: string) => /^remote_[a-z0-9_]{1,41}$/.test(id);

export const localOutbounds = (outbounds: Outbound[] | null) =>
  (outbounds ?? []).filter(item => !isRemoteExit(item.id));

// Syntax only. The Agent and node enforce the public address policy and
// require the exact configured endpoint before any application connection.
export function validTarget(target: string) {
  const match = /^(\d{1,3}(?:\.\d{1,3}){3}):(\d{1,5})$/.exec(target);
  if (!match) return false;
  const parts = match[1].split(".");
  const [a, b, c] = parts.map(Number);
  const port = Number(match[2]);
  return parts.every(part => Number(part) <= 255 && String(Number(part)) === part)
    && a > 0 && a < 224 && a !== 10 && a !== 127 && !(a === 169 && b === 254)
    && !(a === 172 && b >= 16 && b <= 31) && !(a === 192 && b === 168)
    && !(a === 100 && b >= 64 && b <= 127) && match[1] !== "168.63.129.16"
    && !(a === 198 && (b === 18 || b === 19))
    && !["192.0.0", "192.0.2", "192.31.196", "192.52.193", "192.88.99",
      "192.175.48", "198.51.100", "203.0.113"].includes([a, b, c].join("."))
    && String(port) === match[2] && (port === 80 || port === 443 || (port >= 1024 && port <= 65535));
}

export type RemoteTarget = { address: string; ip?: string; port?: string };
export type GatewayExit = { id: string; target: string };
export const dynamicTarget = (address?: string) => address === "public" || address === "dual";

export function remoteTargets(outbounds: Outbound[] | null) {
  const targets = new Map<string, RemoteTarget>();
  for (const { id, target } of outbounds ?? []) {
    if (!validExitID(id) || !target) continue;
    if (dynamicTarget(target)) {
      targets.set(id, { address: target });
      continue;
    }
    if (!validTarget(target)) continue;
    const [ip, port] = target.split(":");
    if (String(Number(port)) === port) targets.set(id, { address: target, ip, port });
  }
  return targets;
}

export function matchesIP(value: string, ip?: string) {
  return !!ip && (value === ip || value === ip + "/32");
}

// The first IP-only format did not persist the port. Never infer an
// endpoint for a process or domain, or silently replace a saved binding.
export function matchesTarget(rule: RoutingRule, target?: RemoteTarget) {
  if (!target) return false;
  if (dynamicTarget(target.address)) {
    return rule.remote_target === target.address && ["process", "domain", "ip"].includes(rule.match_type);
  }
  if (rule.match_type === "ip") {
    return matchesIP(rule.value, target.ip) && (rule.remote_target == null || rule.remote_target === target.address);
  }
  return (rule.match_type === "process" || rule.match_type === "domain") && rule.remote_target === target.address;
}
