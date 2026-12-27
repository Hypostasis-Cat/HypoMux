import type { appServices, MultipathStatus } from "../platform/services";

// Design fixture only. No sockets, host calls, plans or real credentials.
export function previewMultipath(): typeof appServices.multipath {
  let current: MultipathStatus = { state: "idle" };
  let started = 0;
  return {
    start: async request => {
      started = Date.now();
      current = { ...request, state: "running" };
      return current;
    },
    stop: async () => current = { state: "idle" },
    status: async () => {
      if (current.state === "listening" && Date.now() - started >= 600000) current = { state: "idle" };
      if (current.state !== "running" || Date.now() - started < 700) return current;
      if (current.mode === "proxy") {
        return current = { ...current, state: "listening", expires_at: new Date(started + 600000).toISOString(),
          proxy: { address: "127.0.0.1:49152", user: "preview", password: "offline-preview-only" } };
      }
      const upload = current.mode === "paired";
      const shared = current.mode === "shared";
      const adaptive = current.scheduler === "adaptive";
      const bytes = upload ? 1048576 : 1572864;
      const total = bytes + (upload ? 52 : 112);
      const first = Math.floor(total * (shared && adaptive ? .79 : .51));
      return current = { ...current, state: "completed", result: {
        direction: upload ? "upload" : "download", bytes, mbps: shared ? 1.12 : 2.16, max_gap_ms: 57,
        paths: [{ bytes: first, rtt_ms: 16.1 }, { bytes: total - first, rtt_ms: 22.2 }],
        adaptive: adaptive ? { state: shared ? "shared" : "independent", strategy: shared ? "primary" : "multi",
          primary: shared ? 1 : 0, rounds: 2, single_mbps: shared ? 1.12 : 1.28, joint_mbps: shared ? 1.12 : 2.54 } : undefined,
      } };
    },
  };
}
