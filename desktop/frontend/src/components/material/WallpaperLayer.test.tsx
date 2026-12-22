// @vitest-environment jsdom
import { cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { interfaceStyles } from "../../theme/appearance.types";
import { defaultAppearance } from "../../theme/appearance.presets";
import { WallpaperLayer } from "./WallpaperLayer";

const profile = {
  settings: { ...defaultAppearance },
  backgroundUnavailable: false,
};
const notify = vi.fn();
vi.mock("../../theme/appearance.store", () => ({ useAppearance: () => profile }));
vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "zh" }) }));
vi.mock("../notifications/AppNotifications", () => ({ useAppNotifications: () => ({ notify }) }));

beforeEach(() => {
  profile.settings = { ...defaultAppearance };
  profile.backgroundUnavailable = false;
  notify.mockClear();
});
afterEach(cleanup);

it.each(["system", "builtin", "local", "gradient", "solid"] as const)("retains the %s wallpaper across all window styles", backgroundSource => {
  profile.settings = { ...profile.settings, backgroundSource, localBackgroundUrl: "data:image/png;base64,AAAA" };
  const { container, rerender } = render(<WallpaperLayer />);
  const image = () => container.querySelector(".wallpaper-image");
  const original = image();
  const style = original?.getAttribute("style");
  expect(style).toBeTruthy();
  for (const interfaceStyle of interfaceStyles) {
    profile.settings.interfaceStyle = interfaceStyle;
    rerender(<WallpaperLayer />);
    expect(image()).toBe(original);
    expect(image()?.getAttribute("style")).toBe(style);
    expect(container.querySelectorAll(".wallpaper-layer")).toHaveLength(1);
  }
});

it("reports a missing photo once, including when the window material changes", () => {
  profile.backgroundUnavailable = true;
  const { rerender } = render(<WallpaperLayer />);
  profile.settings.interfaceStyle = "mica";
  rerender(<WallpaperLayer />);
  expect(notify).toHaveBeenCalledTimes(1);
  expect(notify).toHaveBeenCalledWith(expect.objectContaining({ intent: "warning", dedupeKey: "appearance:unavailable" }));
});
