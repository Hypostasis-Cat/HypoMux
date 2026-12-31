import { useEffect, useState } from "react";
import { appServices, type RoutingSnapshot } from "../platform/services";
import { isRemoteExit, matchesTarget, remoteTargets } from "../state/multipath";

// The routing catalog contains eligible exits, not all paired nodes.
// Never read the pairing file (which can contain private configuration) here.
function summarizeExits(snapshot: RoutingSnapshot) {
  const targets = remoteTargets(snapshot.outbounds);
  const matches = new Map<string, number>();
  let changed = 0;
  for (const rule of snapshot.rules ?? []) {
    if (rule.disabled || !isRemoteExit(rule.outbound)) continue;
    if (!matchesTarget(rule, targets.get(rule.outbound))) changed++;
    else matches.set(rule.outbound, (matches.get(rule.outbound) ?? 0) + 1);
  }
  return {
    proxies: snapshot.proxies ?? [],
    exits: Array.from(targets, ([id, target]) => ({ id, target: target.address, count: matches.get(id) ?? 0,
      label: snapshot.outbounds?.find(o => o.id === id)?.label })),
    changed, restart: snapshot.restart_required && snapshot.restart_reason === "remote_exit",
  };
}

export function useGatewayExits(open: boolean) {
  const [catalog, setCatalog] = useState<ReturnType<typeof summarizeExits> | null>();
  const [revision, setRevision] = useState(0);
  const refresh = () => setRevision(n => n + 1);
  useEffect(() => {
    if (!open) return;
    let current = true;
    setCatalog(undefined);
    void appServices.routing.snapshot().then(snapshot => {
      if (current) setCatalog(summarizeExits(snapshot));
    }).catch(() => { if (current) setCatalog(null); });
    window.addEventListener("focus", refresh);
    window.addEventListener("hypomux:config-changed", refresh);
    return () => {
      current = false;
      window.removeEventListener("focus", refresh);
      window.removeEventListener("hypomux:config-changed", refresh);
    };
  }, [open, revision]);
  return { catalog, refresh };
}
