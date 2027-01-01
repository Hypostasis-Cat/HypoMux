// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useEngineState } from "./useEngineState";
import { publishProxyPreferences } from "./systemProxyTakeover";

const mocks = vi.hoisted(() => ({
  agentID: "first", settings: vi.fn(), snapshot: vi.fn(), start: vi.fn(), stop: vi.fn(),
  preflight: vi.fn(), latest: vi.fn(), view: vi.fn(), wait: vi.fn(), polls: [] as Array<() => Promise<void>>,
}));
vi.mock("../platform/runtime", () => ({ isDesktopRuntime: () => true }));
vi.mock("../platform/serialPoll", () => ({ startSerialPoll: (task: () => Promise<void>) => { mocks.polls.push(task); return () => {}; } }));
vi.mock("../platform/services", async importOriginal => ({
  ...(await importOriginal<typeof import("../platform/services")>()),
  appServices: {
    engine: {
      snapshot: mocks.snapshot,
      start: mocks.start,
      stop: mocks.stop,
      view: mocks.view,
      wait: mocks.wait,
    },
    adapters: { list: async () => [{ id: "a", name: "Ethernet", selected: true, weight: 1 }] },
    settings: { get: mocks.settings },
    routing: { listProcesses: async () => [] },
    tun: { preflight: mocks.preflight },
    diagnostics: { latest: mocks.latest },
  },
}));

const snapshot = {
  phase: "running", mode: "proxy", download_bps: 4096, upload_bps: 1024, connections: 2,
  adapters: [{ id: "a", download_bps: 4096, upload_bps: 1024, connections: 2 }],
};
beforeEach(() => {
  vi.clearAllMocks(); mocks.polls = [];
  mocks.agentID = "first";
  mocks.view.mockImplementation(async () => ({ agent_id: mocks.agentID, sequence: 1, snapshot: await mocks.snapshot() }));
  mocks.wait.mockImplementation(async () => ({ agent_id: mocks.agentID, sequence: 2, snapshot: await mocks.snapshot() }));
  mocks.settings.mockResolvedValue({ weighted: false, system_proxy_takeover: false, socks_port: 10800, http_port: 10801 });
  mocks.snapshot.mockResolvedValue(snapshot);
  mocks.latest.mockResolvedValue({ results: [] });
});
afterEach(() => { cleanup(); vi.useRealTimers(); });

it("keeps the last accepted history across metadata changes, missed samples and a rolling window", async () => {
  const point = (i: number) => ({
    at: new Date(i * 1000).toISOString(), download_bps: i, upload_bps: 0, links: { a: i },
    nic: { links: { a: { download_bps: i * 2, upload_bps: 0 } } },
  });
  const view = { agent_id: "first", snapshot, sequence: 60, history_keep: 0, history: Array.from({ length: 60 }, (_, i) => point(i)) };
  mocks.view.mockResolvedValueOnce(view);
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.history).toHaveLength(60));
  const previous = result.current.history;
  mocks.wait.mockResolvedValueOnce({ ...view, sequence: 61, history_keep: 60, history: undefined });
  await act(async () => { await mocks.polls[0](); });
  expect(mocks.wait).toHaveBeenCalledWith(60, "first");
  expect(result.current.history).toBe(previous);
  mocks.wait.mockResolvedValueOnce({ ...view, sequence: 64, history_keep: 58, history: [point(60), point(61)] });
  await act(async () => { await mocks.polls[0](); });
  expect(mocks.wait).toHaveBeenLastCalledWith(61, "first");
  expect(result.current.history).toEqual([...previous.slice(2), point(60), point(61)]);
  expect(result.current.history[0]).toBe(previous[2]);
  expect(previous[0]).toEqual(point(0));
  mocks.wait.mockResolvedValueOnce({ ...view, sequence: 65, history: [point(0)] });
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.history).toEqual([point(0)]);
  mocks.wait.mockResolvedValueOnce({ ...view, sequence: 66, history: undefined, snapshot: { ...snapshot, phase: "stopped" } });
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.history).toEqual([]);
});

it("resynchronizes with a full read if a history delta cannot use its requested base", async () => {
  const view = { agent_id: "first", snapshot, sequence: 10, history_keep: 0 };
  mocks.view.mockResolvedValueOnce(view);
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.loading).toBe(false));
  mocks.wait.mockResolvedValueOnce({ ...view, sequence: 11, history_keep: 3 });
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.telemetryError).not.toBe("");
  await act(async () => { await mocks.polls[0](); });
  expect(mocks.view).toHaveBeenCalledTimes(2);
  expect(result.current.telemetryError).toBe("");
});

it("skips idle clock changes but still publishes settings, errors and a new session on a legacy Agent", async () => {
  const stopped = { ...snapshot, phase: "stopped", adapters: null, sampled_at: "first", weighted: false };
  mocks.snapshot.mockResolvedValue(stopped);
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.loading).toBe(false));
  const idle = result.current;
  mocks.snapshot.mockResolvedValue({ ...stopped, sampled_at: "second" });
  await act(async () => { await mocks.polls[0](); });
  expect(mocks.wait).toHaveBeenCalledWith(1, undefined);
  expect(result.current).toBe(idle);
  mocks.snapshot.mockResolvedValue({ ...stopped, mode: "tun", core_version: "updated" });
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.mode).toBe("tun");
  expect(result.current.coreVersion).toBe("updated");
  mocks.snapshot.mockResolvedValue({ ...stopped, stale: true, reason: "offline" });
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.telemetryError).toBe("offline");
  mocks.snapshot.mockResolvedValue(snapshot);
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.phase).toBe("running");
  expect(result.current.telemetryError).toBe("");
});

it("leaves persistent failures in the session snapshot and only sends one-off hints to the toast queue", async () => {
  const onError = vi.fn();
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "degraded", reason: "Link offline" });
  const { result } = renderHook(() => useEngineState(onError));
  await waitFor(() => expect(result.current.phase).toBe("degraded"));
  expect(result.current.snapshot.reason).toBe("Link offline");
  expect(onError).not.toHaveBeenCalled();
  mocks.snapshot.mockResolvedValue({ ...snapshot, reason: "提示：旧版配置" });
  await act(async () => { await mocks.polls[0](); await mocks.polls[0](); });
  expect(onError).toHaveBeenCalledExactlyOnceWith("提示：旧版配置");
});

it("loads manual-proxy throughput even when optional diagnostics fail", async () => {
  mocks.latest.mockRejectedValue(new Error("diagnostics offline"));
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.phase).toBe("running"));
  expect(result.current.systemProxyTakeover).toBe(false);
  expect(result.current.totalDownload).toBe(4096);
  expect(result.current.adapters[0].uploadBPS).toBe(1024);
  expect(result.current.telemetryError).toBe("");
});

it("exposes NIC traffic separately from the runtime shared with active connections", async () => {
  const total = { download_bps: 47250000, upload_bps: 1100000 };
  const nic = { total, links: { a: total } };
  mocks.snapshot.mockResolvedValue({ ...snapshot, nic });
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.nic).toEqual(nic));
  expect(result.current.totalDownload).toBe(4096);
  expect(result.current.adapters[0].downloadBPS).toBe(4096);
});

it("does not credit a replacement adapter with traffic keyed by a former alias", async () => {
  mocks.snapshot.mockResolvedValue({ ...snapshot, adapters: [{ ...snapshot.adapters[0], id: "Ethernet" }] });
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.phase).toBe("running"));
  expect(result.current.totalDownload).toBe(4096);
  expect(result.current.adapters[0]).toMatchObject({ downloadBPS: 0, uploadBPS: 0, connections: 0 });
});

it("reports the committed proxy until stopped, then shows the new saved preferences", async () => {
  const active_proxy = { http_port: 8110, socks_port: 8111, system_proxy_takeover: false };
  mocks.snapshot.mockResolvedValue({ ...snapshot, active_proxy });
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.phase).toBe("running"));
  act(() => publishProxyPreferences({ http_port: 8120, socks_port: 8121, system_proxy_takeover: true }));
  expect(result.current.ports).toEqual({ http: 8110, socks: 8111 });
  expect(result.current.systemProxyTakeover).toBe(false);
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "stopped" });
  await act(async () => { await result.current.refreshTelemetry(); });
  expect(result.current.ports).toEqual({ http: 8120, socks: 8121 });
  expect(result.current.systemProxyTakeover).toBe(true);
});

it("keeps live scheduling when a settings read from before a CLI change arrives late", async () => {
  let finish!: (value: object) => void;
  mocks.settings.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  mocks.snapshot.mockResolvedValue({ ...snapshot, mode: "tun", weighted: true, strategy: "weighted" });
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.strategy).toBe("weighted"));
  await act(async () => {
    finish({ mode: "proxy", weighted: false, strategy: "round-robin", http_port: 8081, socks_port: 8080 });
  });
  expect(result.current.mode).toBe("tun");
  expect(result.current.strategy).toBe("weighted");
  expect(result.current.weighted).toBe(true);
  expect(result.current.ports.http).toBe(8081);
});

it("refreshes saved settings once on Agent replacement without replaying commands", async () => {
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "stopped" });
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.loading).toBe(false));
  mocks.agentID = "replacement";
  mocks.settings.mockResolvedValue({ weighted: false, http_port: 9101, socks_port: 9100, system_proxy_takeover: true });
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.ports).toEqual({ http: 9101, socks: 9100 });
  expect(result.current.systemProxyTakeover).toBe(true);
  await act(async () => { await mocks.polls[0](); });
  expect(mocks.settings).toHaveBeenCalledTimes(2);
  expect(mocks.start).not.toHaveBeenCalled();
  expect(mocks.stop).not.toHaveBeenCalled();
});

it("recovers saved ports after a failed first connection without waiting for another restart", async () => {
  mocks.snapshot.mockRejectedValueOnce(new Error("not connected"));
  mocks.settings.mockRejectedValueOnce(new Error("not connected"));
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.telemetryError).toBe("not connected"));
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "stopped" });
  mocks.settings.mockResolvedValue({ weighted: false, http_port: 9301, socks_port: 9300, system_proxy_takeover: false });
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.ports).toEqual({ http: 9301, socks: 9300 });
  expect(result.current.systemProxyTakeover).toBe(false);
  await act(async () => { await mocks.polls[0](); });
  expect(mocks.settings).toHaveBeenCalledTimes(2);
  expect(mocks.start).not.toHaveBeenCalled();
});

it("retries a failed inventory load on the slow poll, without retrying on every sample", async () => {
  mocks.settings.mockRejectedValueOnce(new Error("inventory unavailable"));
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.loading).toBe(false));
  mocks.settings.mockResolvedValue({ weighted: false, http_port: 9041, socks_port: 9040 });
  await act(async () => { await mocks.polls[0](); });
  expect(mocks.settings).toHaveBeenCalledTimes(1);
  await act(async () => { await mocks.polls[1](); });
  expect(result.current.ports).toEqual({ http: 9041, socks: 9040 });
  await act(async () => { await mocks.polls[1](); });
  expect(mocks.settings).toHaveBeenCalledTimes(2);
});

it("keeps the saved startup mode if an outdated idle sample arrives later", async () => {
  mocks.settings.mockResolvedValue({ mode: "proxy", weighted: true, strategy: "weighted" });
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "stopped", mode: "tun", weighted: false, stale: true });
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.loading).toBe(false));
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.mode).toBe("proxy");
  expect(result.current.strategy).toBe("weighted");
  expect(result.current.telemetryError).not.toBe("");
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "stopped", mode: "tun", weighted: false });
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.mode).toBe("tun");
  expect(result.current.strategy).toBe("round-robin");
});

it("marks failed polls unavailable and restores live data after retry", async () => {
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.phase).toBe("running"));
  mocks.snapshot.mockRejectedValueOnce(new Error("telemetry offline"));
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.telemetryError).toBe("telemetry offline");
  expect(result.current.totalDownload).toBe(4096);
  mocks.snapshot.mockResolvedValue({ ...snapshot, download_bps: 8192 });
  await act(async () => { await result.current.refreshTelemetry(); });
  expect(result.current.telemetryError).toBe("");
  expect(result.current.totalDownload).toBe(8192);
});

it("bounds a hung poll so subsequent retries can recover", async () => {
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.phase).toBe("running"));
  vi.useFakeTimers();
  mocks.snapshot.mockImplementationOnce(() => new Promise(() => {}));
  await act(async () => {
    const pending = mocks.polls[0]();
    await vi.advanceTimersByTimeAsync(8_000);
    await pending;
  });
  expect(result.current.telemetryError).not.toBe("");
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.telemetryError).toBe("");
});

it("ignores an older failed poll after a newer retry succeeds", async () => {
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.phase).toBe("running"));
  let rejectOld!: (error: Error) => void;
  mocks.snapshot.mockImplementationOnce(() => new Promise((_, reject) => { rejectOld = reject; }));
  let oldPoll!: Promise<void>;
  act(() => { oldPoll = mocks.polls[0](); });
  mocks.snapshot.mockResolvedValue({ ...snapshot, download_bps: 8192 });
  await act(async () => { await result.current.refreshTelemetry(); });
  await act(async () => { rejectOld(new Error("old poll failed")); await oldPoll; });
  expect(result.current.telemetryError).toBe("");
  expect(result.current.totalDownload).toBe(8192);
});

it("does not submit a cancelled start if preflight returns late", async () => {
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "stopped", mode: "tun" });
  let release!: () => void;
  mocks.preflight.mockImplementation(() => new Promise(resolve => {
    release = () => resolve({ ready: true, issues: [] });
  }));
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.loading).toBe(false));
  let starting!: Promise<void>;
  await act(async () => { starting = result.current.toggleEngine(); });
  expect(mocks.preflight).toHaveBeenCalled();
  await act(async () => result.current.toggleEngine());
  await act(async () => { release(); await starting; });
  expect(result.current.phase).toBe("stopped");
  expect(mocks.start).not.toHaveBeenCalled();
  expect(mocks.stop).not.toHaveBeenCalled();
});

it("submits the exact TUN check the user confirmed, and never starts without one", async () => {
  const stopped = { ...snapshot, phase: "stopped", mode: "tun" };
  mocks.snapshot.mockResolvedValue(stopped);
  const check = { ready: true, issues: [{ level: "warning" }] };
  mocks.preflight.mockResolvedValueOnce(check).mockResolvedValueOnce({ ...check, confirmation_id: "checked" });
  mocks.start.mockResolvedValue(stopped);
  const confirm = vi.fn(async () => true);
  const error = vi.fn();
  const { result } = renderHook(() => useEngineState(error, confirm));
  await waitFor(() => expect(result.current.mode).toBe("tun"));
  await act(async () => result.current.toggleEngine());
  expect(mocks.start).not.toHaveBeenCalled();
  expect(error).toHaveBeenCalled();
  await act(async () => result.current.toggleEngine());
  expect(mocks.start).toHaveBeenCalledExactlyOnceWith("tun", "checked");
});

it("cancels a login wait via Stop without submitting another start or preflight", async () => {
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "waiting_network", mode: "tun" });
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.phase).toBe("waiting_network"));
  expect(result.current.transitioning).toBe(true);
  const stopped = { ...snapshot, phase: "stopped", mode: "tun" };
  mocks.snapshot.mockResolvedValue(stopped);
  mocks.stop.mockResolvedValue(stopped);
  await act(async () => result.current.toggleEngine());
  expect(result.current.phase).toBe("stopped");
  expect(mocks.stop).toHaveBeenCalledOnce();
  expect(mocks.preflight).not.toHaveBeenCalled();
  expect(mocks.start).not.toHaveBeenCalled();
});

it("sends Stop for an accepted start and ignores the superseded start's response", async () => {
  const stopped = { ...snapshot, phase: "stopped" };
  mocks.snapshot.mockResolvedValue(stopped);
  let rejectStart!: (reason: Error) => void;
  mocks.start.mockImplementation(() => new Promise((_, reject) => { rejectStart = reject; }));
  mocks.stop.mockResolvedValue(stopped);
  const onError = vi.fn();
  const { result } = renderHook(() => useEngineState(onError));
  await waitFor(() => expect(result.current.loading).toBe(false));
  let starting!: Promise<void>;
  await act(async () => { starting = result.current.toggleEngine(); });
  expect(result.current.phase).toBe("starting");
  await act(async () => result.current.toggleEngine());
  expect(mocks.stop).toHaveBeenCalledOnce();
  await act(async () => { rejectStart(new Error("cancelled by stop")); await starting; });
  expect(result.current.phase).toBe("stopped");
  expect(onError).not.toHaveBeenCalled();
});

it("keeps waiting for a slow native stop and does not poll over it", async () => {
  const error = vi.fn();
  const { result } = renderHook(() => useEngineState(error));
  await waitFor(() => expect(result.current.phase).toBe("running"));
  vi.useFakeTimers();
  let complete!: (value: typeof snapshot) => void;
  mocks.stop.mockImplementationOnce(() => new Promise(resolve => { complete = resolve; }));
  let pending!: Promise<void>;
  act(() => { pending = result.current.toggleEngine(); });
  const before = mocks.snapshot.mock.calls.length;
  await act(async () => {
    await vi.advanceTimersByTimeAsync(70_000);
    await mocks.polls[0]();
  });
  expect(mocks.snapshot).toHaveBeenCalledTimes(before);
  expect(result.current.phase).toBe("stopping");
  expect(error).not.toHaveBeenCalled();
  await act(async () => { complete({ ...snapshot, phase: "stopped" }); await pending; });
  expect(mocks.stop).toHaveBeenCalledOnce();
});

it("recovers the actual phase on a lost response without posting another toggle", async () => {
  const error = vi.fn();
  const { result } = renderHook(() => useEngineState(error));
  await waitFor(() => expect(result.current.phase).toBe("running"));
  mocks.stop.mockRejectedValueOnce(new Error("lost reply"));
  let complete!: (value: typeof snapshot) => void;
  mocks.snapshot.mockImplementationOnce(() => new Promise(resolve => { complete = resolve; }));
  let pending!: Promise<void>;
  await act(async () => { pending = result.current.toggleEngine(); });
  expect(result.current.phase).toBe("stopping");
  expect(error).toHaveBeenCalledWith("lost reply");
  await act(async () => { complete({ ...snapshot, phase: "stopped" }); await pending; });
  expect(result.current.phase).toBe("stopped");
  expect(mocks.stop).toHaveBeenCalledOnce();
  expect(mocks.start).not.toHaveBeenCalled();
});

it("retries a failed cleanup with Stop and clears the recovery action on success", async () => {
  const failed = { ...snapshot, mode: "tun", phase: "failed", cleanup_pending: true };
  mocks.snapshot.mockResolvedValue(failed);
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.cleanupPending).toBe(true));
  mocks.stop.mockRejectedValueOnce(new Error("cleanup pending"));
  await act(async () => { await result.current.toggleEngine(); });
  expect(result.current.cleanupPending).toBe(true);
  const stopped = { ...snapshot, phase: "stopped" };
  mocks.snapshot.mockResolvedValue(stopped);
  mocks.stop.mockResolvedValueOnce(stopped);
  await act(async () => { await result.current.toggleEngine(); });
  expect(mocks.stop).toHaveBeenCalledTimes(2);
  expect(mocks.start).not.toHaveBeenCalled();
  expect(mocks.preflight).not.toHaveBeenCalled();
  expect(result.current.phase).toBe("stopped");
  expect(result.current.cleanupPending).toBe(false);
});

it("keeps polling a remote rebind and routes cancellation to stop without submitting another start", async () => {
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "starting", binding_refresh: "ipv6" });
  const { result } = renderHook(() => useEngineState(vi.fn()));
  await waitFor(() => expect(result.current.bindingRefresh).toBe("ipv6"));
  mocks.snapshot.mockResolvedValue({ ...snapshot, phase: "starting", binding_refresh: "retry" });
  await act(async () => { await mocks.polls[0](); });
  expect(result.current.bindingRefresh).toBe("retry");
  const stopped = { ...snapshot, phase: "stopped" };
  mocks.stop.mockResolvedValueOnce(stopped);
  mocks.snapshot.mockResolvedValue(stopped);
  await act(async () => { await result.current.toggleEngine(); });
  expect(mocks.stop).toHaveBeenCalledTimes(1);
  expect(mocks.start).not.toHaveBeenCalled();
  expect(result.current.phase).toBe("stopped");
  expect(result.current.bindingRefresh).toBeUndefined();
});
