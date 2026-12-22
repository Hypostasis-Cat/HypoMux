// @vitest-environment jsdom
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { AppearanceProvider, useAppearance } from "./appearance.store";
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

it.each([false, true, "false", undefined])("retires the old window switch (%s) but keeps valid HeroUI choices and photos", async glassWindow => {
  const legacy = { glassWindow, material: "solid", panelBlur: 18, panelOpacity: 64 };
  const supported = { workspaceSurface: "secondary", cardSurface: "tertiary", dialogBackdrop: "transparent",
    accentPreset: "purple", backgroundSource: "builtin", builtinBackground: "soft-bloom" };
  mocks.load.mockResolvedValue({ ...legacy, ...supported });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  const root = document.documentElement;
  expect(appearance.settings).toMatchObject(supported);
  for (const key of Object.keys(legacy)) expect(appearance.settings).not.toHaveProperty(key);
  expect(root.hasAttribute("data-glass")).toBe(false);
  expect(root.hasAttribute("data-material")).toBe(false);
  expect(mocks.save).not.toHaveBeenCalled();
  expect(mocks.native).toHaveBeenCalledWith({ accent: expect.any(String), mode: "light" });
  mocks.native.mockClear();
  act(() => appearance.update({ workspaceSurface: "transparent" }));
  expect(mocks.native).not.toHaveBeenCalled();
  await act(async () => { await appearance.flushPersistence(); });
  const profile = mocks.save.mock.calls[0][0];
  for (const key of Object.keys(legacy)) expect(profile).not.toHaveProperty(key);
  expect(profile).toMatchObject({ ...supported, workspaceSurface: "transparent" });
  cleanup();
  mocks.load.mockResolvedValue(profile);
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings).toEqual(profile);
});

it("rejects unsupported surface variants without resetting the rest of the profile", async () => {
  mocks.load.mockResolvedValue({ workspaceSurface: "mica", cardSurface: "acrylic", dialogBackdrop: "solid", radius: 20 });
  await act(async () => { render(<AppearanceProvider><Probe /></AppearanceProvider>); });
  expect(appearance.settings).toMatchObject({ workspaceSurface: "default", cardSurface: "default", dialogBackdrop: "blur", radius: 20 });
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
