// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { isDesktopRuntime } from "../platform/runtime";
import { defaultAppearance } from "./appearance.presets";
import { appearancePersistence, backgroundService } from "./background.service";

const host = vi.hoisted(() => ({ desktop: vi.fn(), load: vi.fn(), save: vi.fn() }));
vi.mock("@wailsio/runtime", () => ({ System: { IsDesktop: host.desktop } }));
vi.mock("../platform/services", () => ({ appServices: { appearance: { load: host.load, save: host.save } } }));

const local = { ...defaultAppearance, backgroundSource: "local" as const,
  localBackgroundUrl: "data:image/png;base64," + "A".repeat(120000) };

beforeEach(() => {
  vi.resetAllMocks();
  host.desktop.mockReturnValue(true);
  host.load.mockResolvedValue(null);
});
afterEach(() => {
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("matches the desktop image signature even if the file association is incorrect", async () => {
  const renamed = new File([Uint8Array.of(0xff, 0xd8, 0xff)], "photo.png", { type: "image/png" });
  expect(await backgroundService.readImage(renamed, "unsupported")).toBe("data:image/jpeg;base64,/9j/");
  const gif = new File(["GIF89a"], "photo.png", { type: "image/png" });
  await expect(backgroundService.readImage(gif, "unsupported")).rejects.toThrow("unsupported");
});

it("uses desktop storage before Wails finishes injecting the environment", async () => {
  host.desktop.mockReturnValue(false);
  vi.stubGlobal("chrome", { webview: { postMessage: vi.fn() } });
  host.load.mockResolvedValue(JSON.stringify(local));
  expect(await appearancePersistence.load()).toEqual(local);
  await appearancePersistence.save({ ...local, radius: 12 });
  expect(JSON.parse(host.save.mock.calls[0][0])).not.toHaveProperty("localBackgroundUrl");
});

it("keeps the browser preview separate from native storage", async () => {
  host.desktop.mockReturnValue(false);
  vi.stubGlobal("__WAILS__", {});
  expect(isDesktopRuntime()).toBe(false);
  await appearancePersistence.save(defaultAppearance);
  expect(await appearancePersistence.load()).toEqual(defaultAppearance);
  expect(host.load).not.toHaveBeenCalled();
  expect(host.save).not.toHaveBeenCalled();
});

it("can repair a lost asset when retrying after a failed metadata edit", async () => {
  await appearancePersistence.load();
  await appearancePersistence.save(local);
  host.save.mockRejectedValueOnce(new Error("image missing"));
  const edit = { ...local, backgroundBlur: 21 };
  await expect(appearancePersistence.save(edit)).rejects.toThrow("image missing");
  expect(JSON.parse(host.save.mock.calls[1][0])).not.toHaveProperty("localBackgroundUrl");
  await appearancePersistence.save(edit);
  expect(JSON.parse(host.save.mock.calls[2][0])).toEqual(edit);
});

it("retries a large background after failure and omits only a successfully saved image", async () => {
  expect(isDesktopRuntime()).toBe(true);
  await appearancePersistence.load();
  let fail!: (error: Error) => void;
  host.save.mockReturnValueOnce(new Promise<void>((_, reject) => { fail = reject; }));
  const first = appearancePersistence.save(local);
  const second = appearancePersistence.save({ ...local, radius: 12 });
  await Promise.resolve();
  expect(host.save).toHaveBeenCalledTimes(1);
  fail(new Error("write failed"));
  await expect(first).rejects.toThrow("write failed");
  await second;
  await appearancePersistence.save({ ...local, radius: 14 });
  const saved = host.save.mock.calls.map(([payload]) => JSON.parse(payload));
  expect(saved[0]).toEqual(local);
  expect(saved[1]).toEqual({ ...local, radius: 12 });
  expect(saved[2]).not.toHaveProperty("localBackgroundUrl");
  expect(saved[2].radius).toBe(14);
});
