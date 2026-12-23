import { afterEach, describe, expect, it, vi } from "vitest";
import { startSerialPoll } from "./serialPoll";

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

function page(initial = "visible") {
  const target = Object.assign(new EventTarget(), { visibilityState: initial });
  vi.stubGlobal("document", target);
  return (state: string) => {
    target.visibilityState = state;
    target.dispatchEvent(new Event("visibilitychange"));
  };
}

describe("startSerialPoll", () => {
  it("disarms the timer while hidden and coalesces missed refreshes on restore", async () => {
    vi.useFakeTimers();
    const show = page();
    const task = vi.fn(async () => {});
    const stop = startSerialPoll(task, () => 100);
    await vi.advanceTimersByTimeAsync(30);
    show("hidden");
    expect(vi.getTimerCount()).toBe(0);
    await vi.advanceTimersByTimeAsync(40);
    show("visible");
    await vi.advanceTimersByTimeAsync(29);
    expect(task).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(task).toHaveBeenCalledTimes(1);
    show("hidden");
    await vi.advanceTimersByTimeAsync(5000);
    show("visible");
    await vi.advanceTimersByTimeAsync(0);
    expect(task).toHaveBeenCalledTimes(2);
    stop();
    show("hidden");
    show("visible");
    expect(vi.getTimerCount()).toBe(0);
  });

  it("waits for visibility at startup and never overlaps a pending request", async () => {
    vi.useFakeTimers();
    const show = page("hidden");
    let finish!: () => void;
    const task = vi.fn(() => new Promise<void>(resolve => { finish = resolve; }));
    const stop = startSerialPoll(task, 100, { immediate: true });
    expect(task).not.toHaveBeenCalled();
    expect(vi.getTimerCount()).toBe(0);
    show("visible");
    await vi.advanceTimersByTimeAsync(0);
    show("hidden");
    show("visible");
    await vi.advanceTimersByTimeAsync(500);
    expect(task).toHaveBeenCalledTimes(1);
    show("hidden");
    finish();
    await vi.advanceTimersByTimeAsync(500);
    expect(vi.getTimerCount()).toBe(0);
    stop();
  });

  it("does not start another request until the previous request settles", async () => {
    vi.useFakeTimers();
    let resolve: () => void = () => undefined;
    let calls = 0;
    const stop = startSerialPoll(() => {
      calls += 1;
      return new Promise<void>((done) => { resolve = done; });
    }, 100, { immediate: true });

    expect(calls).toBe(1);
    await vi.advanceTimersByTimeAsync(500);
    expect(calls).toBe(1);
    resolve();
    await vi.advanceTimersByTimeAsync(99);
    expect(calls).toBe(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(calls).toBe(2);
    stop();
  });

  it("stops future work", async () => {
    vi.useFakeTimers();
    const task = vi.fn(() => Promise.resolve());
    const stop = startSerialPoll(task, 100);
    stop();
    await vi.advanceTimersByTimeAsync(500);
    expect(task).not.toHaveBeenCalled();
  });
});
