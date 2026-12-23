// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { desktopPlatform } from "./desktop";

const close = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
const byName = vi.hoisted(() => vi.fn());
vi.mock("@wailsio/runtime", () => ({ Browser: {}, Call: { ByName: byName }, Window: { Close: close }, System: {} }));

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("matchMedia", () => ({ matches: false }));
  close.mockClear();
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  delete document.documentElement.dataset.motion;
});

it("serializes backdrop switches, retries a rejected material, and ignores border failures", async () => {
  let finish!: () => void;
  const pending = new Promise<void>(resolve => { finish = resolve; });
  const calls: string[] = [];
  byName.mockImplementation(async (method: string, value: string) => {
    if (method.endsWith(".SetWindowMaterial")) {
      calls.push(value);
      if (calls.length === 1) await pending;
      if (calls.length === 2) return { applied: false, fallback: true };
    }
    const applied = !method.endsWith(".SetWindowAccent");
    return { applied, fallback: !applied };
  });
  const apply = (material: "mica" | "acrylic" | "solid") =>
    desktopPlatform.setWindowAppearance({ material, mode: "light", accent: "#1674f5" });
  const first = apply("mica");
  const second = apply("acrylic");
  await Promise.resolve();
  expect(calls).toEqual(["mica"]);
  finish();
  expect((await first).applied).toBe(true);
  expect((await second).fallback).toBe(true);
  expect((await apply("acrylic")).applied).toBe(true);
  await apply("acrylic");
  await apply("solid");
  expect(calls).toEqual(["mica", "acrylic", "acrylic", "solid"]);
});

it("coalesces slider input and only sends new blur values to the native layer", async () => {
  byName.mockReset().mockResolvedValue({ applied: true, fallback: false });
  const apply = (acrylicBlur: number) =>
    desktopPlatform.setWindowAppearance({ material: "acrylic", mode: "light", accent: "#2975dc", acrylicBlur });
  await apply(0);
  await Promise.all([apply(3), apply(28), apply(72)]);
  await apply(72);
  const changes = byName.mock.calls.filter(([method]) => method.endsWith(".SetWindowMaterial"));
  expect(changes.map(call => call.slice(1))).toEqual([["acrylic", 0], ["acrylic", 72]]);
  expect(byName.mock.calls.filter(([method]) => method.endsWith(".SetWindowTheme"))).toHaveLength(1);
  await desktopPlatform.setWindowAppearance({ material: "solid", mode: "light", accent: "#2975dc" });
  expect(byName).toHaveBeenLastCalledWith(expect.stringMatching(/SetWindowMaterial$/), "solid", 0);
});

it("notifies the host immediately and joins the pending save for the close acknowledgement", async () => {
  let release!: () => void;
  const flush = vi.fn(() => new Promise<void>(resolve => { release = resolve; }));
  const closing = desktopPlatform.close(flush);
  expect(desktopPlatform.close(flush)).toBe(closing);
  await vi.advanceTimersByTimeAsync(0);
  expect(close).toHaveBeenCalledOnce();
  expect(desktopPlatform.flushBeforeClose(flush)).toBe(closing);
  await vi.advanceTimersByTimeAsync(500);
  expect(flush).toHaveBeenCalledOnce();
  expect(document.documentElement.classList.contains("window-closing")).toBe(true);
  release();
  await closing;
  expect(close).toHaveBeenCalledOnce();
  expect(vi.getTimerCount()).toBe(0);
  expect(document.documentElement.classList.contains("window-closing")).toBe(false);
});

it("waits for the caption animation even if persistence is already complete", async () => {
  const flush = vi.fn().mockResolvedValue(undefined);
  const closing = desktopPlatform.close(flush);
  const ack = vi.fn();
  void desktopPlatform.flushBeforeClose(flush).then(ack);
  await vi.advanceTimersByTimeAsync(0);
  expect(close).toHaveBeenCalledOnce();
  expect(ack).not.toHaveBeenCalled();
  await vi.runAllTimersAsync();
  await closing;
  expect(ack).toHaveBeenCalledOnce();
  expect(flush).toHaveBeenCalledOnce();
  await desktopPlatform.flushBeforeClose(flush);
  expect(flush).toHaveBeenCalledTimes(2);
});

it("bounds a stalled save and still honors reduced motion on the next close", async () => {
  const closing = desktopPlatform.close(() => new Promise<void>(() => {}));
  await vi.advanceTimersByTimeAsync(2500);
  await closing;
  expect(close).toHaveBeenCalledOnce();
  document.documentElement.dataset.motion = "off";
  const next = desktopPlatform.close();
  await vi.advanceTimersByTimeAsync(0);
  await next;
  expect(close).toHaveBeenCalledTimes(2);
});
