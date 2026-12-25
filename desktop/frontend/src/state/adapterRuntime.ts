import type { HomeAdapter, EnginePhase, EngineMode } from "./useEngineState";
import type { AdapterView, DiagnosticResult, EngineSnapshot } from "../platform/services";
import type { SaveHandle } from "../platform/latestSaveQueue";

export type PolicySession = {
  phase: EnginePhase;
  mode: EngineMode;
  preview: boolean;
  transitioning: boolean;
  cleanupPending: boolean;
  snapshot?: EngineSnapshot;
};

export type HealthUpdate =
  | { kind: "diagnostics"; results: DiagnosticResult[] }
  | { kind: "selection"; adapters: AdapterView[]; handle: SaveHandle<AdapterView[] | null> }
  | { kind: "rescan"; adapters: AdapterView[] };

export const lastLinkNotice = "聚合运行时至少需要保留一张参与网卡 / Keep at least one adapter enabled while aggregation is running.";

export const adapterListKey = (items: readonly AdapterView[]) => JSON.stringify(items.map((item) => ({
  id: item.id,
  name: item.name,
  description: item.description,
  address: item.address,
  sourceIPv6: item.source_ipv6,
  ipv6IfIndex: item.ipv6_if_index,
  ipv6Gateway: item.ipv6_gateway,
  ipv6Metric: item.ipv6_metric,
  ipv6AutomaticMetric: item.ipv6_automatic_metric,
  prefixLength: item.prefix_length,
  ifIndex: item.if_index,
  gateway: item.gateway,
  dnsServers: item.dns_servers,
  metric: item.metric,
  automaticMetric: item.automatic_metric,
  selected: item.selected,
  allowed: item.allowed,
  weight: item.weight,
  kind: item.kind,
  operational: item.operational,
  isVirtual: item.is_virtual,
})));

// One snapshot per window. Throughput changes every second, but only the
// visible workspace that consumes link data needs to hear about them.
export function createAdapterRuntime() {
  let current: HomeAdapter[] | undefined;
  let policy: PolicySession | undefined;
  let inventory: HomeAdapter[] | undefined;
  let inventoryKey: string | undefined;
  const listeners = new Set<() => void>();
  const healthListeners = new Set<(update: HealthUpdate) => void>();
  return {
    getPolicySession: () => policy,
    publishPolicySession(next: PolicySession) {
      policy = next;
      listeners.forEach(listener => listener());
    },
    publishHealth(update: HealthUpdate) {
      healthListeners.forEach(listener => listener(update));
    },
    subscribeHealth(listener: (update: HealthUpdate) => void) {
      healthListeners.add(listener);
      return () => { healthListeners.delete(listener); };
    },
    getSnapshot: () => current,
    getInventory: () => inventory,
    publish(next: HomeAdapter[] | undefined) {
      if (current === next) return;
      current = next;
      // Settings and diagnostics only use the adapter configuration.
      const key = next && adapterListKey(next);
      if (key !== inventoryKey) {
        inventoryKey = key;
        inventory = next;
      }
      listeners.forEach(listener => listener());
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
  };
}
