// @vitest-environment jsdom
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { AppearanceProvider, useAppearance } from "./appearance.store";
import { defaultAppearance } from "./appearance.presets";
import type { AppearanceSettings } from "./appearance.types";

const host = vi.hoisted(() => ({ load: vi.fn(), save: vi.fn(), native: vi.fn() }));
vi.mock("./background.service", () => ({
  appearancePersistence: { load: host.load, save: host.save },
  loadLegacyBrowserAppearance: () => null,
}));
vi.mock("../platform/desktop", () => ({ desktopPlatform: { setWindowAppearance: host.native } }));

let current: ReturnType<typeof useAppearance>;
function Probe() {
  current = useAppearance();
  return null;
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("matchMedia", () => ({ matches: true, addEventListener() {}, removeEventListener() {} }));
  host.native.mockResolvedValue({ applied: false, fallback: true });
  host.save.mockResolvedValue(undefined);
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.resetAllMocks();
  localStorage.clear();
  document.documentElement.removeAttribute("data-theme");
});

it("waits for the initial native theme once, even if the caption change fails", async () => {
  let fail!: (error: Error) => void;
  host.load.mockResolvedValue({ ...defaultAppearance, mode: "system" });
  host.native.mockReturnValueOnce(new Promise<void>((_, reject) => { fail = reject; }));
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(host.native).toHaveBeenCalledWith(expect.objectContaining({ mode: "dark" }));
  expect(current.windowReady).toBe(false);
  await act(async () => { fail(new Error("caption unavailable")); });
  expect(current.windowReady).toBe(true);
  await act(async () => { current.update({ mode: "light" }); });
  expect(current.windowReady).toBe(true);
});

it("allows launch with the boot theme if the desktop profile stalls", async () => {
  host.load.mockReturnValue(new Promise(() => {}));
  render(<AppearanceProvider><Probe /></AppearanceProvider>);
  expect(current.windowReady).toBe(false);
  act(() => { vi.advanceTimersByTime(1000); });
  expect(current.windowReady).toBe(true);
  expect(host.save).not.toHaveBeenCalled();
});

it("keeps the boot theme and merges early edits into a delayed desktop profile before saving", async () => {
  document.documentElement.dataset.theme = "dark";
  let finish!: (value: AppearanceSettings) => void;
  host.load.mockReturnValue(new Promise<AppearanceSettings>(resolve => { finish = resolve; }));
  render(<AppearanceProvider><Probe /></AppearanceProvider>);
  expect(current.resolvedMode).toBe("dark");
  act(() => current.update({ cardSurface: "transparent", radius: 18 }));
  await act(async () => { vi.advanceTimersByTime(450); });
  expect(current.windowReady).toBe(false);
  expect(host.save).not.toHaveBeenCalled();
  expect(host.native).not.toHaveBeenCalled();

  await act(async () => {
    finish({ ...defaultAppearance, mode: "system", workspaceSurface: "secondary", fontFamily: "serif" });
  });
  expect(current.resolvedMode).toBe("dark");
  expect(current.settings).toMatchObject({
    mode: "system", cardSurface: "transparent", radius: 18, workspaceSurface: "secondary", fontFamily: "serif",
  });
  expect(localStorage.getItem("hypomux.appearance.mode")).toBe("system");
  await act(async () => { vi.advanceTimersByTime(310); });
  expect(host.save).toHaveBeenCalledExactlyOnceWith(current.settings);
});

it("does not overwrite the boot hint or a native profile when reading it fails", async () => {
  const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
  localStorage.setItem("hypomux.appearance.mode", "dark");
  host.load.mockRejectedValue(new Error("unavailable"));
  try {
    await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
    await act(async () => { vi.advanceTimersByTime(400); });
    expect(current.persistenceError).toBe("unavailable");
    expect(current.windowReady).toBe(true);
    expect(localStorage.getItem("hypomux.appearance.mode")).toBe("dark");
    act(() => current.update({ chartFill: 75 }));
    await act(async () => { vi.advanceTimersByTime(500); });
    expect(host.save).not.toHaveBeenCalled();
    host.load.mockResolvedValue({ ...defaultAppearance, mode: "dark", backgroundSource: "builtin" });
    await act(async () => current.retryPersistence());
    expect(current.settings).toMatchObject({ mode: "dark", backgroundSource: "builtin", chartFill: 75 });
    await act(async () => { vi.advanceTimersByTime(350); });
    expect(host.save).toHaveBeenCalledExactlyOnceWith(current.settings);
    expect(current.persistenceError).toBeUndefined();
    expect(current.persistenceState).toBe("saved");
  } finally {
    consoleError.mockRestore();
  }
});

it("does not rewrite an untouched profile and retries only the latest edited settings", async () => {
  host.load.mockResolvedValue({ ...defaultAppearance, backgroundSource: "gradient", gradientBackground: {}, backgroundScale: "unknown" });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  await act(async () => { vi.advanceTimersByTime(350); });
  expect(host.save).not.toHaveBeenCalled();
  expect(current.settings).toMatchObject({ gradientBackground: defaultAppearance.gradientBackground, backgroundScale: "cover" });
  host.save.mockRejectedValueOnce(new Error("disk full"));
  act(() => current.update({ radius: 19 }));
  expect(current.persistenceState).toBe("saving");
  await act(async () => { vi.advanceTimersByTime(350); });
  expect(current.persistenceError).toBe("disk full");
  act(() => current.retryPersistence());
  await act(async () => { vi.advanceTimersByTime(350); });
  expect(host.save).toHaveBeenCalledTimes(2);
  expect(host.save).toHaveBeenLastCalledWith(current.settings);
  expect(current.persistenceState).toBe("saved");
});
