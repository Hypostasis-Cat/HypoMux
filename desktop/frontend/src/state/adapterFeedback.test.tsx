// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useEngineState } from "./useEngineState";
import { adapterSaveQueue } from "../platform/adapterSaveQueue";
import type { AdapterView } from "../platform/services";

const mocks = vi.hoisted(() => ({ list: vi.fn(), refresh: vi.fn(), save: vi.fn(), saveSelected: vi.fn(), diagnosticResults: [] as any[], runtimeAdapters: [] as any[] }));
vi.mock("../platform/runtime", () => ({ isDesktopRuntime: () => true }));
vi.mock("../platform/serialPoll", () => ({ startSerialPoll: () => () => {} }));
vi.mock("../platform/services", () => ({
  appServices: {
    adapters: mocks,
    settings: { get: async () => ({ weighted: false, hide_virtual_adapters: false }) },
    diagnostics: { latest: async () => ({ results: mocks.diagnosticResults }) },
    engine: { view: async () => ({ sequence: 1, snapshot: { phase: "running", mode: "proxy", adapters: mocks.runtimeAdapters, download_bps: 0 } }) },
  },
  withServiceTimeout: (task: Promise<unknown>) => task,
}));

const adapters = [
  { id: "a", name: "Ethernet", selected: true, weight: 1 },
  { id: "b", name: "WLAN", selected: false, weight: 1 },
];
const added = adapters.map((adapter) => ({ ...adapter, selected: true }));

describe("adapter application feedback", () => {
  beforeEach(() => { vi.clearAllMocks(); mocks.list.mockResolvedValue(adapters); });
  afterEach(() => { cleanup(); mocks.diagnosticResults = []; mocks.runtimeAdapters = []; });

  it("does not let a saved diagnostic override live Core health", async () => {
    mocks.list.mockResolvedValue([{ ...adapters[0], address: "192.0.2.10", operational: true }]);
    mocks.diagnosticResults = [{ adapter_id: "a", address: "192.0.2.10", status: "available", completed_at: new Date().toISOString(), sent: 10, received: 0, loss_rate: 100 }];
    mocks.runtimeAdapters = [{ id: "a", health_state: "failed" }];
    const { result } = renderHook(() => useEngineState(vi.fn()));
    await waitFor(() => expect(result.current.loading).toBe(false));
    expect(result.current.visibleAdapters[0].health).toBe("failed");
  });

  it("waits for backend confirmation before reporting success, even with zero traffic", async () => {
    let confirm!: (value: unknown) => void;
    mocks.save.mockImplementation(() => new Promise((resolve) => { confirm = resolve; }));
    const { result } = renderHook(() => useEngineState(vi.fn()));
    await waitFor(() => expect(result.current.loading).toBe(false));
    act(() => result.current.toggleAdapter("b", true));
    expect(result.current.adapterFeedback?.status).toBe("pending");
    await act(async () => confirm(added));
    expect(result.current.adapterFeedback?.status).toBe("success");
    expect(result.current.adapterFeedback?.changes).toEqual([{ id: "b", name: "WLAN", selected: true }]);
  });

  it("reports an error when the saved selection does not contain the added adapter", async () => {
    mocks.save.mockResolvedValue(adapters);
    const { result } = renderHook(() => useEngineState(vi.fn()));
    await waitFor(() => expect(result.current.loading).toBe(false));
    await act(async () => result.current.toggleAdapter("b", true));
    expect(result.current.adapterFeedback?.status).toBe("error");
    expect(result.current.adapters[1].selected).toBe(false);
  });

  it("recovers authoritative selection after failure and reports a successful retry", async () => {
    const onError = vi.fn();
    mocks.save.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(added);
    const { result } = renderHook(() => useEngineState(onError));
    await waitFor(() => expect(result.current.loading).toBe(false));
    await act(async () => result.current.toggleAdapter("b", true));
    expect(result.current.adapterFeedback?.status).toBe("error");
    expect(result.current.adapters[1].selected).toBe(false);
    await act(async () => onError.mock.calls[0][1]());
    expect(result.current.adapterFeedback?.status).toBe("success");
  });

  it("keeps accumulated changes pending until the latest queued save completes", async () => {
    const resolves: ((value: unknown) => void)[] = [];
    mocks.save.mockImplementation(() => new Promise((resolve) => resolves.push(resolve)));
    const { result } = renderHook(() => useEngineState(vi.fn()));
    await waitFor(() => expect(result.current.loading).toBe(false));
    act(() => result.current.toggleAdapter("b", true));
    act(() => result.current.updateWeight("a", 2));
    await act(async () => resolves[0](added));
    expect(result.current.adapterFeedback?.status).toBe("pending");
    await act(async () => resolves[1](added.map((adapter) => ({ ...adapter, weight: 2 }))));
    expect(result.current.adapterFeedback?.status).toBe("success");
    expect(result.current.adapterFeedback?.changes[0].id).toBe("b");
  });

  it("only confirms the latest weight from a burst and rejects a mismatched saved weight", async () => {
    const resolves: ((value: unknown) => void)[] = [];
    mocks.save.mockImplementation(() => new Promise(resolve => resolves.push(resolve)));
    const { result } = renderHook(() => useEngineState(vi.fn()));
    await waitFor(() => expect(result.current.loading).toBe(false));
    act(() => {
      result.current.updateWeight("a", 2);
      result.current.updateWeight("a", 3);
      result.current.updateWeight("a", 4);
    });
    expect(result.current.adapterFeedback).toEqual({
      status: "pending", changes: [{ id: "a", name: "Ethernet", weight: 4 }],
    });
    await act(async () => resolves[0]([{ ...adapters[0], weight: 2 }, adapters[1]]));
    expect(result.current.adapters[0].weight).toBe(4);
    expect(result.current.adapterFeedback?.status).toBe("pending");
    await act(async () => resolves[1](adapters));
    expect(mocks.save).toHaveBeenCalledTimes(2);
    expect(result.current.adapterFeedback?.status).toBe("error");
    expect(result.current.adapters[0].weight).toBe(1);
  });

  it("coalesces a burst of ten-link edits without losing earlier optimistic choices", async () => {
    const rows = Array.from({ length: 10 }, (_, i) => ({ ...adapters[1], id: String(i), name: "Link " + i, selected: i < 2 }));
    mocks.list.mockResolvedValue(rows);
    let finish!: () => void;
    mocks.save.mockImplementationOnce(() => new Promise(resolve => { finish = () => resolve(rows); }))
      .mockImplementation(async (_mode, _weighted, next) => next);
    const { result } = renderHook(() => useEngineState(vi.fn()));
    await waitFor(() => expect(result.current.loading).toBe(false));
    act(() => {
      for (let i = 2; i < 10; i++) result.current.toggleAdapter(String(i), true);
    });
    expect(result.current.adapterFeedback?.changes).toHaveLength(8);
    expect(result.current.selected).toHaveLength(10);
    await act(async () => finish());
    expect(mocks.save).toHaveBeenCalledTimes(2);
    expect(result.current.selected).toHaveLength(10);
    expect(result.current.adapterFeedback?.status).toBe("success");
  });

  it("does not let an earlier rescan replace a newer selection", async () => {
    let complete!: (rows: unknown) => void;
    mocks.refresh.mockImplementationOnce(() => new Promise(resolve => { complete = resolve; }));
    mocks.save.mockResolvedValue(added);
    const { result } = renderHook(() => useEngineState(vi.fn()));
    await waitFor(() => expect(result.current.loading).toBe(false));
    act(() => { void result.current.refreshAdapters(); });
    await act(async () => result.current.toggleAdapter("b", true));
    await act(async () => complete(adapters));
    expect(result.current.selected).toHaveLength(2);
    expect(result.current.refreshing).toBe(false);
    expect(result.current.refreshed).toBe(false);
  });

  it("confirms only applied rescans, keeping the previous list on failure", async () => {
    const notify = vi.fn();
    mocks.refresh.mockResolvedValueOnce(added).mockRejectedValueOnce(new Error("scan failed"));
    const { result } = renderHook(() => useEngineState(notify));
    await waitFor(() => expect(result.current.loading).toBe(false));
    await act(async () => result.current.refreshAdapters());
    expect(result.current.refreshed).toBe(true);
    expect(result.current.selected).toHaveLength(2);
    await act(async () => result.current.refreshAdapters());
    expect(result.current.refreshed).toBe(false);
    expect(result.current.refreshing).toBe(false);
    expect(result.current.selected).toHaveLength(2);
    expect(notify).toHaveBeenCalledWith("scan failed", expect.any(Function));
  });

  it("follows an edit submitted by Diagnostics without issuing a second save", async () => {
    mocks.saveSelected.mockResolvedValueOnce(added);
    const { result } = renderHook(() => useEngineState(vi.fn()));
    await waitFor(() => expect(result.current.loading).toBe(false));
    await act(async () => {
      const handle = adapterSaveQueue.enqueue({ selectedIDs: ["a", "b"] });
      result.current.applyHealthUpdate({ kind: "selection", adapters: added as AdapterView[], handle });
      await handle.done;
    });
    expect(mocks.save).not.toHaveBeenCalled();
    expect(result.current.selected).toHaveLength(2);
    expect(result.current.adapterFeedback?.status).toBe("success");
  });

  it("clears a failed write after a confirmed reload and ignores its obsolete retry", async () => {
    const notify = vi.fn();
    mocks.save.mockRejectedValueOnce(new Error("offline")).mockResolvedValueOnce(added);
    const { result } = renderHook(() => useEngineState(notify));
    await waitFor(() => expect(result.current.loading).toBe(false));
    await act(async () => result.current.toggleAdapter("b", true));
    const retry = notify.mock.calls[0][1];
    await expect(adapterSaveQueue.flush()).resolves.toBeUndefined();
    await act(async () => result.current.toggleAdapter("b", true));
    await act(async () => retry());
    expect(mocks.save).toHaveBeenCalledTimes(2);
    expect(result.current.selected).toHaveLength(2);
  });

  it("does not create success feedback for a rejected last-adapter removal", async () => {
    const onError = vi.fn();
    const { result } = renderHook(() => useEngineState(onError));
    await waitFor(() => expect(result.current.phase).toBe("running"));
    act(() => result.current.selectAll(false));
    expect(mocks.save).not.toHaveBeenCalled();
    expect(result.current.adapterFeedback).toBeNull();
    expect(onError).toHaveBeenCalledOnce();
  });
});
