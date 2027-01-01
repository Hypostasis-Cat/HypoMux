// @vitest-environment jsdom
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AppearanceProvider, useAppearance } from "./appearance.store";
import { defaultAppearance } from "./appearance.presets";
const mocks = vi.hoisted(() => ({ load: vi.fn(), save: vi.fn(), native: vi.fn() }));
vi.mock("./background.service", () => ({ appearancePersistence: { load: mocks.load, save: mocks.save }, loadLegacyBrowserAppearance: () => null }));
vi.mock("../platform/desktop", () => ({ desktopPlatform: { setWindowAppearance: mocks.native } }));
let appearance: ReturnType<typeof useAppearance>;
function Probe() { appearance = useAppearance(); return null; }
beforeEach(() => {
  vi.useFakeTimers();
  vi.clearAllMocks();
  mocks.load.mockResolvedValue(null);
  mocks.save.mockResolvedValue(undefined);
  mocks.native.mockResolvedValue({ applied: true, fallback: false });
  vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
});
afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals(); });

it("defaults old or unsupported notification positions to the top and persists a valid selection", async () => {
  mocks.load.mockResolvedValueOnce({ ...defaultAppearance, notificationPlacement: "invalid" });
  let first!: ReturnType<typeof render>;
  await act(async () => { first = render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings.notificationPlacement).toBe("top");
  act(() => appearance.update({ notificationPlacement: "bottom end" }));
  await act(async () => { await appearance.flushPersistence(); });
  const saved = mocks.save.mock.calls.at(-1)![0];
  expect(saved.notificationPlacement).toBe("bottom end");
  first.unmount();
  mocks.load.mockResolvedValueOnce(saved);
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings.notificationPlacement).toBe("bottom end");
});

it("starts in opaque light mode and saves transparency without reapplying DWM", async () => {
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings).toMatchObject({
    mode: "light", interfaceStyle: "default", backgroundSource: "system", glassTransparency: 80, acrylicBlur: 0,
  });
  const root = document.documentElement;
  expect(root.dataset.nativeBackdrop).toBeUndefined();
  expect(root.dataset.theme).toBe("light");
  await act(async () => appearance.update({ interfaceStyle: "acrylic" }));
  mocks.native.mockClear();
  expect(root.dataset.nativeBackdrop).toBe("acrylic");
  expect(root.style.getPropertyValue("--glass-transparency")).toBe("0.8");
  act(() => appearance.update({ glassTransparency: -10 }));
  expect(root.style.getPropertyValue("--glass-transparency")).toBe("0");
  act(() => appearance.update({ glassTransparency: 150 }));
  expect(root.style.getPropertyValue("--glass-transparency")).toBe("1");
  act(() => appearance.update({ glassTransparency: 35 }));
  await act(async () => { await appearance.flushPersistence(); });
  expect(mocks.native).not.toHaveBeenCalled();
  expect(mocks.save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ glassTransparency: 35 }));
  cleanup();
  mocks.load.mockResolvedValue(mocks.save.mock.calls[0][0]);
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(root.style.getPropertyValue("--glass-transparency")).toBe("0.35");
  expect(root.dataset.nativeBackdrop).toBe("acrylic");
});

it("applies and persists the bounded acrylic radius separately from wallpaper blur", async () => {
  mocks.load.mockResolvedValue({ interfaceStyle: "acrylic", acrylicBlur: 1000, glassBlur: 13 });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(mocks.native).toHaveBeenLastCalledWith(expect.objectContaining({ material: "acrylic", acrylicBlur: 96 }));
  expect(document.documentElement.hasAttribute("data-acrylic-blur")).toBe(true);
  await act(async () => appearance.update({ acrylicBlur: -1 }));
  expect(document.documentElement.hasAttribute("data-acrylic-blur")).toBe(false);
  expect(mocks.native).toHaveBeenLastCalledWith(expect.objectContaining({ acrylicBlur: 0 }));
  await act(async () => appearance.update({ acrylicBlur: 42 }));
  expect(document.documentElement.dataset.nativeBackdrop).toBe("acrylic");
  await act(async () => appearance.update({ interfaceStyle: "glass" }));
  expect(document.documentElement.hasAttribute("data-acrylic-blur")).toBe(false);
  expect(document.documentElement.style.getPropertyValue("--glass-blur")).toBe("13px");
  expect(mocks.native).toHaveBeenLastCalledWith(expect.objectContaining({ material: "solid", acrylicBlur: undefined }));
  await act(async () => { await appearance.flushPersistence(); });
  expect(mocks.save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ acrylicBlur: 42, glassBlur: 13 }));
});

it("leaves the Windows tint intact when only standard acrylic is available", async () => {
  mocks.load.mockResolvedValue({ interfaceStyle: "acrylic", acrylicBlur: 24 });
  mocks.native.mockResolvedValueOnce({ applied: true, fixedBlur: true });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.fixedBlur).toBe(true);
  expect(document.documentElement.dataset.nativeBackdrop).toBe("acrylic");
  expect(document.documentElement.hasAttribute("data-acrylic-blur")).toBe(false);
});

it("previews slider changes immediately and coalesces saves without changing the native theme", async () => {
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  await act(async () => { vi.advanceTimersByTime(300); });
  mocks.save.mockClear(); mocks.native.mockClear();
  const theme = appearance.fluentTheme;
  act(() => appearance.update({ chartFill: 55 }));
  act(() => { vi.advanceTimersByTime(200); });
  act(() => appearance.update({ chartFill: 70, radius: 16 }));
  expect(document.documentElement.style.getPropertyValue("--hm-chart-fill")).toBe("0.7");
  expect(appearance.fluentTheme).toBe(theme);
  expect(mocks.native).not.toHaveBeenCalled();
  expect(mocks.save).not.toHaveBeenCalled();
  await act(async () => { vi.advanceTimersByTime(300); });
  expect(mocks.save).toHaveBeenCalledTimes(1);
  expect(mocks.save).toHaveBeenCalledWith(expect.objectContaining({ chartFill: 70, radius: 16 }));
});

it.each([false, true, "false", undefined])("retires the legacy window switch (%s) without losing the wallpaper or palette", async glassWindow => {
  const retired = { glassWindow, material: "solid", panelBlur: 18, panelOpacity: 64,
    workspaceSurface: "secondary", cardSurface: "tertiary", dialogBackdrop: "transparent" };
  const supported = { accentPreset: "purple", backgroundSource: "builtin", builtinBackground: "soft-bloom" };
  mocks.load.mockResolvedValue({ ...retired, ...supported });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings).toMatchObject({ ...supported, interfaceStyle: "default" });
  expect(mocks.save).not.toHaveBeenCalled();
  expect(mocks.native).toHaveBeenCalledWith({ accent: expect.any(String), mode: "light", material: "solid" });
  mocks.native.mockClear();
  act(() => appearance.update({ interfaceStyle: "glass" }));
  expect(document.documentElement.dataset.theme).toBe("glass-light");
  expect(mocks.native).not.toHaveBeenCalled();
  await act(async () => { await appearance.flushPersistence(); });
  const profile = mocks.save.mock.calls[0][0];
  for (const key of Object.keys(retired)) expect(profile).not.toHaveProperty(key);
  expect(profile).toMatchObject({ ...supported, interfaceStyle: "glass" });
  cleanup();
  mocks.load.mockResolvedValue(profile);
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings).toEqual(profile);
});

it("maps the old transparent pair to glass and bounds invalid profile values", async () => {
  mocks.load.mockResolvedValue({ workspaceSurface: "transparent", cardSurface: "transparent", glassBlur: 500, radius: 20 });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings).toMatchObject({ interfaceStyle: "glass", glassBlur: 48, radius: 20 });
  cleanup();
  mocks.load.mockResolvedValue({ interfaceStyle: "tabbed", glassBlur: -5, radius: 20 });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings).toMatchObject({ interfaceStyle: "default", glassBlur: 1, radius: 20 });
});

it("only uncovers the accepted Windows backdrop, retaining the choice on fallback", async () => {
  const root = document.documentElement;
  mocks.load.mockResolvedValue({ interfaceStyle: "mica", mode: "dark" });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(root.dataset.theme).toBe("glass-dark");
  expect(root.classList.contains("dark")).toBe(true);
  expect(root.dataset.nativeBackdrop).toBe("mica");
  mocks.native.mockResolvedValueOnce({ applied: false, fallback: true });
  await act(async () => appearance.update({ interfaceStyle: "acrylic" }));
  expect(root.dataset.nativeBackdrop).toBeUndefined();
  expect(appearance.materialFallback).toBe(true);
  expect(appearance.settings.interfaceStyle).toBe("acrylic");
  await act(async () => appearance.update({ mode: "light" }));
  expect(root.dataset.nativeBackdrop).toBe("acrylic");
  expect(root.classList.contains("dark")).toBe(false);
  await act(async () => appearance.update({ interfaceStyle: "default" }));
  expect(root.dataset.nativeBackdrop).toBeUndefined();
  expect(root.dataset.theme).toBe("light");
  expect(mocks.native).toHaveBeenLastCalledWith(expect.objectContaining({ material: "solid" }));
});

it("ignores late backdrop responses after switching to the in-app background", async () => {
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  let resolve!: (result: object) => void;
  mocks.native.mockReturnValueOnce(new Promise(done => { resolve = done; }));
  act(() => appearance.update({ interfaceStyle: "mica" }));
  expect(document.documentElement.dataset.nativeBackdrop).toBeUndefined();
  await act(async () => appearance.update({ interfaceStyle: "glass" }));
  await act(async () => resolve({ applied: true, fallback: false }));
  expect(document.documentElement.dataset.nativeBackdrop).toBeUndefined();
  expect(appearance.materialFallback).toBe(false);
});

it("moves the stored legacy 10px radius default to Fluent's 8px card radius", async () => {
  mocks.load.mockResolvedValue({ schemaVersion: 2, radius: 10, presetId: "fluent-solid", material: "solid" });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings.presetId).toBe("fluent-solid");
  expect(appearance.settings).not.toHaveProperty("material");
  expect(appearance.settings.radius).toBe(8);
  expect(appearance.settings.schemaVersion).toBe(3);
  cleanup();
  mocks.load.mockResolvedValue({ schemaVersion: 3, radius: 10 });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings.radius).toBe(10);
});
it("drops non-local photo references before painting the wallpaper or its thumbnail", async () => {
  mocks.load.mockResolvedValue({ backgroundSource: "local", localBackgroundUrl: "https://example.invalid/remote.png" });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings.backgroundSource).toBe("system");
  expect(appearance.settings.localBackgroundUrl).toBeUndefined();
});

it("shows a recoverable photo warning once and never saves it as a preference", async () => {
  mocks.load.mockResolvedValue({ backgroundSource: "system", localBackgroundUnavailable: true, radius: 18,
    motion: "obsolete", density: true, fieldOutline: "false", cardGlow: 0, monospaceNumbers: null, accentPreset: "unknown" });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.backgroundUnavailable).toBe(true);
  expect(appearance.settings).toMatchObject({ radius: 18, motion: "standard", density: "standard",
    fieldOutline: false, cardGlow: true, monospaceNumbers: false, accentPreset: "hypomux" });
  expect(mocks.save).not.toHaveBeenCalled();
  act(() => appearance.update({ backgroundSource: "builtin" }));
  expect(appearance.backgroundUnavailable).toBe(false);
  await act(async () => { await appearance.flushPersistence(); });
  expect(mocks.save.mock.calls[0][0]).not.toHaveProperty("localBackgroundUnavailable");
});

it("flushes the most recent pending appearance when leaving the document", async () => {
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  act(() => appearance.update({ chartFill: 61 }));
  await act(async () => { window.dispatchEvent(new Event("pagehide")); });
  expect(mocks.save).toHaveBeenCalledTimes(1);
  expect(mocks.save).toHaveBeenCalledWith(expect.objectContaining({ chartFill: 61 }));
  await act(async () => { vi.advanceTimersByTime(300); });
  expect(mocks.save).toHaveBeenCalledTimes(1);
});

it("joins a slow caption-close save without sending a second copy on pagehide", async () => {
  let release!: () => void;
  mocks.save.mockReturnValueOnce(new Promise<void>(resolve => { release = resolve; }));
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  act(() => appearance.update({ backgroundSource: "builtin", builtinBackground: "soft-bloom" }));
  const closing = appearance.flushPersistence();
  expect(mocks.save).toHaveBeenCalledExactlyOnceWith(appearance.settings);
  expect(appearance.flushPersistence()).toBe(closing);
  await act(async () => {
    window.dispatchEvent(new Event("pagehide"));
    vi.advanceTimersByTime(600);
  });
  expect(appearance.persistenceState).toBe("saving");
  expect(mocks.save).toHaveBeenCalledOnce();
  await act(async () => { release(); await closing; });
  expect(appearance.persistenceState).toBe("saved");
});

it("merges edits into a slow loading profile before acknowledging a native close", async () => {
  let load!: (v: object) => void;
  mocks.load.mockReturnValueOnce(new Promise(resolve => { load = resolve; }));
  render(<AppearanceProvider><Probe /></AppearanceProvider>);
  let closing!: Promise<void>;
  act(() => {
    appearance.update({ backgroundSource: "builtin", builtinBackground: "soft-bloom" });
    closing = appearance.flushPersistence();
  });
  expect(mocks.save).not.toHaveBeenCalled();
  await act(async () => {
    load({ schemaVersion: 3, radius: 18, mode: "dark", chartFill: 65 });
    await closing;
    vi.advanceTimersByTime(500);
  });
  expect(mocks.save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({
    radius: 18, mode: "dark", chartFill: 65, backgroundSource: "builtin", builtinBackground: "soft-bloom",
  }));
  expect(appearance.persistenceState).toBe("saved");
});

it("flushes same-turn edits without waiting for a render or scheduling a duplicate", async () => {
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  await act(async () => {
    appearance.update({ chartFill: 41 });
    appearance.update({ radius: 16 });
    await appearance.flushPersistence();
  });
  await act(async () => { vi.advanceTimersByTime(500); });
  expect(mocks.save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ chartFill: 41, radius: 16 }));
});

describe("theme transitions", () => {
  function capture(update: () => void) {
    let skip!: () => void;
    let finish!: () => void;
    const ready = new Promise<void>((_, reject) => { skip = () => reject(new Error("skipped")); });
    const finished = new Promise<void>(resolve => { finish = resolve; });
    return { update, ready, finished, skipTransition: vi.fn(skip), finish };
  }
  const start = vi.fn(capture);
  beforeEach(async () => {
    Object.assign(document, { startViewTransition: start });
    await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  });
  afterEach(() => { Reflect.deleteProperty(document, "startViewTransition"); });

  it("saves the chosen theme even if a native close precedes the first frame", async () => {
    await act(async () => {
      appearance.update({ mode: "dark" });
      await appearance.flushPersistence();
    });
    expect(mocks.save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ mode: "dark" }));
    expect(appearance.resolvedMode).toBe("light");
    const frame = start.mock.results[0].value;
    await act(async () => { frame.update(); frame.finish(); });
    expect(appearance.resolvedMode).toBe("dark");
    expect(document.documentElement.dataset.themeTransition).toBeUndefined();
    expect(document.documentElement.style.getPropertyValue("--hm-theme-r")).toBe("");
  });

  it("ignores a skipped capture that runs after a newer selection", async () => {
    act(() => appearance.update({ mode: "dark", radius: 11 }));
    const frame = start.mock.results[0].value;
    act(() => appearance.update({ mode: "system" }));
    expect(frame.skipTransition).toHaveBeenCalledOnce();
    await act(async () => { frame.update(); frame.finish(); await appearance.flushPersistence(); });
    expect(appearance.settings).toMatchObject({ mode: "system", radius: 11 });
    expect(mocks.save).toHaveBeenCalledExactlyOnceWith(appearance.settings);
  });

  it("keeps the new capture active when the old animation finishes", async () => {
    act(() => appearance.update({ mode: "dark" }));
    const first = start.mock.results[0].value;
    act(() => first.update());
    act(() => appearance.update({ mode: "light" }));
    await act(async () => { first.finish(); });
    expect(document.documentElement.dataset.themeTransition).toBe("true");
    const second = start.mock.results[1].value;
    await act(async () => { second.update(); second.finish(); });
    expect(appearance.resolvedMode).toBe("light");
    expect(document.documentElement.dataset.themeTransition).toBeUndefined();
  });

  it.each(["reduced", "off"] as const)("applies a combined mode and %s motion edit immediately", motion => {
    act(() => appearance.update({ mode: "dark", motion }));
    expect(appearance.resolvedMode).toBe("dark");
    act(() => appearance.update({ mode: "light" }));
    expect(appearance.resolvedMode).toBe("light");
    expect(start).not.toHaveBeenCalled();
  });

  it("respects the system preference even with standard app motion", () => {
    vi.stubGlobal("matchMedia", () => ({ matches: true }));
    act(() => appearance.update({ mode: "dark" }));
    expect(appearance.resolvedMode).toBe("dark");
    expect(start).not.toHaveBeenCalled();
  });
});

it("never flushes over a failed initial read and retries with the original user edits", async () => {
  const log = vi.spyOn(console, "error").mockImplementation(() => undefined);
  try {
    mocks.load.mockRejectedValueOnce(new Error("profile unavailable"));
    await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
    await act(async () => {
      appearance.update({ chartFill: 68 });
      await appearance.flushPersistence();
    });
    expect(mocks.save).not.toHaveBeenCalled();
    expect(appearance.persistenceError).toBe("profile unavailable");
    mocks.load.mockResolvedValueOnce({ mode: "dark", radius: 12 });
    await act(async () => { appearance.retryPersistence(); });
    await act(async () => { await appearance.flushPersistence(); });
    expect(mocks.save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ mode: "dark", radius: 12, chartFill: 68 }));
  } finally {
    log.mockRestore();
  }
});
