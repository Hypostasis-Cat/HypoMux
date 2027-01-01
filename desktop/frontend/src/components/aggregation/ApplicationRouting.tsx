import { useEffect, useMemo, useState } from "react";
import { appServices, type LocalApp, type RoutingSnapshot } from "../../platform/services";
import { Notice } from "../ui/Notice";
import { proxyRouteLabel } from "../../pages/routing/proxies";

type Context = { fallback?: string; plan?: RoutingSnapshot; unavailable?: boolean };

export function useApplicationRouting(enabled: boolean, revision: number) {
  const [context, setContext] = useState<Context>({});
  useEffect(() => {
    if (!enabled) return;
    let active = true;
    setContext({});
    void Promise.allSettled([appServices.settings.get(), appServices.routing.snapshot()]).then(([settings, routing]) => {
      if (!active) return;
      setContext({
        fallback: settings.status === "fulfilled" ? settings.value.default_outbound?.trim() : undefined,
        plan: routing.status === "fulfilled" ? routing.value : undefined,
        unavailable: settings.status === "rejected" || routing.status === "rejected",
      });
    });
    return () => { active = false; };
  }, [enabled, revision]);
  const protectedDefault = context.fallback === "reject" || /^(nic|remote|proxy)_/.test(context.fallback ?? "");
  return {...context, protectedDefault};
}

// Show possible overlaps, not a second implementation of the routing engine.
// IPs, subscriptions and rule priorities are evaluated on the actual connection.
export function manualOverlaps(apps: LocalApp[], plan?: RoutingSnapshot) {
  const matches = new Map<string, {process: string; value: string; outbound: string}>();
  for (const app of apps) {
    const process = app.process.trim();
    if (!process) continue;
    const domain = app.domain?.trim().toLowerCase();
    for (const rule of plan?.rules ?? []) {
      if (rule.disabled) continue;
      const value = rule.value.trim().toLowerCase();
      const byProcess = rule.match_type === "process" && value === process.toLowerCase();
      const byDomain = rule.match_type === "domain" && domain && (domain === value || domain.endsWith("." + value));
      if (!byProcess && !byDomain) continue;
      matches.set(JSON.stringify([process, value, rule.outbound]), {
        process, value: byProcess ? "" : rule.value, outbound: rule.outbound,
      });
    }
  }
  return [...matches.values()];
}

export function ApplicationRouting({context, apps, only, en}: {
  context: ReturnType<typeof useApplicationRouting>; apps: LocalApp[]; only: boolean; en: boolean;
}) {
  const {fallback, plan, protectedDefault, unavailable} = context;
  const matches = useMemo(() => manualOverlaps(apps, plan), [apps, plan]);
  const label = (outbound: string) => proxyRouteLabel(outbound, plan?.proxies, id => {
    if (id === "aggregation") return en ? "Aggregate" : "聚合";
    if (id === "reject") return en ? "Reject" : "拒绝";
    if (id === "direct") return en ? "Direct" : "直连";
    return plan?.outbounds?.find(o => o.id === id)?.label ?? id;
  }, (zh, english) => en ? english : zh);
  const direct = fallback === "direct" && !only && apps.length > 0;
  if (!unavailable && !protectedDefault && !direct && !matches.length) return null;
  const warning = unavailable || protectedDefault || matches.some(m => m.outbound !== "aggregation");
  return <Notice className="policy-routing" intent={warning ? "warning" : "info"}>
    {unavailable && <div>{en ? "Could not check all routing rules. Reload to retry." : "未能完整读取分流设置，可重新读取后再检查。"}</div>}
    {protectedDefault && fallback && <div>{en
      ? `Default route is ${label(fallback)}. An app list cannot override it.`
      : `默认出口为「${label(fallback)}」，应用名单不能覆盖此设置。`}</div>}
    {direct && <div>{en
      ? "Default is Direct. Only routed aggregate traffic is limited. Enable the app list to aggregate other matches."
      : "默认直连时，仅对已分流到聚合的连接限速。开启上方开关可让名单内未命中分流的流量也走聚合。"}</div>}
    {matches.length > 0 && <>
      <strong>{en ? "Overlapping manual rules" : "可能重叠的手动分流规则"}</strong>
      {matches.slice(0, 3).map(({process, value, outbound}, i) =>
        <div key={i}>{process}{value && ` · ${value}`} → {label(outbound)}</div>)}
      {matches.length > 3 && <div>{en ? `And ${matches.length - 3} more` : `另有 ${matches.length - 3} 项`}</div>}
      <div>{en ? "Rule priority determines the route. Limits apply only to aggregated TCP traffic."
        : "实际出口由分流优先级决定。限速只作用于走聚合的 TCP 连接。"}</div>
    </>}
  </Notice>;
}
