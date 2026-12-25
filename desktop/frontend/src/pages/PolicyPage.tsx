import { useSyncExternalStore } from "react";
import { Spinner } from "@heroui/react";
import { usePageActive } from "../components/shell/PageActivity";
import { LocalPolicyEditor } from "../components/aggregation/LocalPolicyEditor";
import { designPreviewEnabled } from "../preview/enabled";
import type { createAdapterRuntime } from "../state/adapterRuntime";

const pause = () => () => {};

export function PolicyPage({ runtime }: {runtime: ReturnType<typeof createAdapterRuntime>}) {
  const active = usePageActive();
  const subscribe = active ? runtime.subscribe : pause;
  const adapters = useSyncExternalStore(subscribe, runtime.getInventory);
  const session = useSyncExternalStore(subscribe, runtime.getPolicySession);
  if (!session) return <div className="page-loading"><Spinner size="sm" /></div>;
  const running = session.phase === "running" || session.phase === "degraded";
  const stable = !session.transitioning && !session.cleanupPending;
  return <LocalPolicyEditor adapters={adapters ?? []} live={running || !stable}
    liveTun={running && stable && session.mode === "tun"} preview={session.preview || designPreviewEnabled()}
    snapshot={running ? session.snapshot : undefined} />;
}
