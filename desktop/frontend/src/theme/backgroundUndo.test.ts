// @vitest-environment jsdom
import { afterEach, expect, it, vi } from "vitest";
import { defaultAppearance } from "./appearance.presets";
import { appearancePersistence } from "./background.service";

const host = vi.hoisted(() => ({ desktop: vi.fn(), load: vi.fn(), save: vi.fn() }));
vi.mock("../platform/runtime", () => ({ isDesktopRuntime: host.desktop }));
vi.mock("../platform/services", () => ({ appServices: { appearance: { load: host.load, save: host.save } } }));

const url = "/hypomux/appearance/background?v=" + "a".repeat(64);
const original = { ...defaultAppearance, backgroundSource: "local" as const, localBackgroundUrl: url };

afterEach(() => {
  vi.resetAllMocks();
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("restores a native photo even after the desktop removes the original file", async () => {
  host.desktop.mockReturnValue(true);
  host.load.mockResolvedValue(JSON.stringify(original));
  const fetch = vi.fn().mockResolvedValue({ ok: true, blob: async () => new Blob(["abc"], { type: "image/png" }) });
  vi.stubGlobal("fetch", fetch);
  await appearancePersistence.load();
  await appearancePersistence.save({ ...original, radius: 9 });
  expect(fetch).not.toHaveBeenCalled();

  const leave = appearancePersistence.save({ ...original, backgroundSource: "gradient" });
  const undo = appearancePersistence.save(original);
  await Promise.all([leave, undo]);
  await appearancePersistence.save({ ...original, radius: 10 });

  expect(fetch).toHaveBeenCalledExactlyOnceWith(url);
  expect(fetch.mock.invocationCallOrder[0]).toBeLessThan(host.save.mock.invocationCallOrder[1]);
  const snapshots = host.save.mock.calls.map(([data]) => JSON.parse(data));
  expect(snapshots[1]).not.toHaveProperty("localBackgroundUrl");
  expect(snapshots[2].localBackgroundUrl).toBe("data:image/png;base64,YWJj");
  expect(snapshots[3]).not.toHaveProperty("localBackgroundUrl");
});

it("allows replacing an inaccessible stored photo without faking a successful undo", async () => {
  host.desktop.mockReturnValue(true);
  host.load.mockResolvedValue(JSON.stringify(original));
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new Error("file missing")));
  await appearancePersistence.load();
  await appearancePersistence.save(defaultAppearance);
  expect(host.save).toHaveBeenCalledTimes(1);
  await expect(appearancePersistence.save(original)).rejects.toThrow("无法恢复原背景");
  expect(host.save).toHaveBeenCalledTimes(1);
});

it("keeps the selected background when a preview no longer uses the uploaded image", async () => {
  host.desktop.mockReturnValue(false);
  const image = "data:image/png;base64,YWJj";
  await appearancePersistence.save({ ...original, backgroundSource: "gradient", localBackgroundUrl: image });
  const saved = await appearancePersistence.load();
  expect(saved?.backgroundSource).toBe("gradient");
  expect(saved?.localBackgroundUrl).toBeUndefined();
  await appearancePersistence.save({ ...defaultAppearance, localBackgroundUrl: image });
  expect(await appearancePersistence.load()).toEqual(defaultAppearance);
  expect(host.save).not.toHaveBeenCalled();
});
