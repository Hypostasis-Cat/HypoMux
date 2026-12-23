import type { AgentView, EngineSnapshot, TrafficPoint } from "../platform/contracts";

export const emptyHistory: TrafficPoint[] = [];

// Restore the Agent's bounded window from the exact view used for state.wait.
// A failed check invalidates the subscription, so the next read is a full view.
export function readHistory(view: AgentView, base?: AgentView): TrafficPoint[] {
  const keep = view.history_keep ?? 0;
  const added = view.history ?? emptyHistory;
  if (keep === 0) return added.length ? added : emptyHistory;
  if (!Number.isInteger(keep) || keep < 0 || !base?.agent_id || base.agent_id !== view.agent_id ||
      view.sequence < base.sequence || !base.history || keep > base.history.length) {
    throw new Error("Invalid traffic history from HypoMux");
  }
  const retained = keep === base.history.length ? base.history : base.history.slice(-keep);
  return added.length ? retained.concat(added) : retained;
}

// A stopped Agent still advances its clock. No Home controls consume the
// timestamp, but availability, warnings and configuration must stay live.
export function sameIdleSnapshot(previous: EngineSnapshot, next: EngineSnapshot) {
  if (previous.phase !== "stopped" || next.phase !== "stopped" ||
      previous.adapters?.length || next.adapters?.length) return false;
  const keys = Object.keys(next) as (keyof EngineSnapshot)[];
  return keys.length === Object.keys(previous).length &&
    keys.every(key => key === "sampled_at" || key === "adapters" || previous[key] === next[key]);
}
