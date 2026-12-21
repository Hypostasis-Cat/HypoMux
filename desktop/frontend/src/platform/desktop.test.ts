// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { desktopPlatform } from "./desktop";

const close = vi.hoisted(() => vi.fn().mockResolvedValue(undefined));
vi.mock("@wailsio/runtime", () => ({ Browser: {}, Call: {}, Window: { Close: close }, System: {} }));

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

it("coalesces close clicks and keeps the WebView alive for the final write", async () => {
  let release!: () => void;
  const flush = vi.fn(() => new Promise<void>(resolve => { release = resolve; }));
  const closing = desktopPlatform.close(flush);
  expect(desktopPlatform.close(flush)).toBe(closing);
  await vi.advanceTimersByTimeAsync(500);
  expect(flush).toHaveBeenCalledOnce();
  expect(close).not.toHaveBeenCalled();
  release();
  await closing;
  expect(close).toHaveBeenCalledOnce();
  expect(vi.getTimerCount()).toBe(0);
  expect(document.documentElement.classList.contains("window-closing")).toBe(false);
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
