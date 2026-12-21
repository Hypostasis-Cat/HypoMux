import { expect, it } from "vitest";
import { defaultAppearance, resolveAccent } from "./appearance.presets";
import { appearanceColors, matchingTheme, themeOptions, themePatch, workspaceTint } from "./palette";

it("protects text against the worst gradient stop and very dark filtered wallpaper", () => {
  const gradient = { ...defaultAppearance, backgroundSource: "gradient" as const };
  expect(workspaceTint(gradient, "light")).toBe(26);
  expect(workspaceTint(gradient, "dark")).toBeGreaterThan(65);
  expect(workspaceTint({ ...gradient, gradientBackground: "linear-gradient(10deg, #FFFFFF, #000000)" }, "light")).toBe(76);
  const builtin = { ...defaultAppearance, backgroundSource: "builtin" as const };
  expect(workspaceTint(builtin, "dark")).toBe(26);
  expect(workspaceTint({ ...builtin, backgroundBrightness: 30, backgroundContrast: 170 }, "light")).toBeGreaterThan(75);
});

it("keeps displayed brightness monotonic through the automatic contrast adjustment", () => {
  for (const mode of ["light", "dark"] as const) {
    let previous = 0;
    for (let brightness = 30; brightness <= 170; brightness++) {
      const settings = { ...defaultAppearance, backgroundSource: "builtin" as const, backgroundBrightness: brightness, backgroundContrast: 140 };
      const tint = workspaceTint(settings, mode) / 100;
      const base = mode === "dark" ? 0.28 : 0.75;
      const filtered = Math.min(1, Math.max(0, (base * brightness / 100 - 0.5) * 1.4 + 0.5));
      const tone = filtered * (1 - tint) + (mode === "light" ? tint : 0);
      expect(tone).toBeGreaterThanOrEqual(previous - 0.0001);
      previous = tone;
    }
  }
});

it("matches every theme and preserves user-specific settings", () => {
  expect(matchingTheme(defaultAppearance)).toBe(themeOptions[0]);
  for (const theme of themeOptions) {
    const appearance = { ...defaultAppearance, ...themePatch(theme) };
    expect(matchingTheme(appearance)).toBe(theme);
    expect(matchingTheme({ ...appearance, formRadius: appearance.formRadius + 1 })).toBeUndefined();
    expect(Object.keys(themePatch(theme))).not.toContain("backgroundSource");
  }
});

it("keeps bright and dark custom accents visible against the active surface", () => {
  const light = { ...defaultAppearance, accentPreset: "custom" as const, customAccent: "#ffffff" };
  const dark = { ...light, customAccent: "#000000" };
  expect(appearanceColors(light, "light").foreground).not.toBe("#ffffff");
  expect(appearanceColors(dark, "dark").foreground).toBe("#ffffff");
  expect(appearanceColors(light, "light").highlight).not.toBe(light.customAccent);
  expect(appearanceColors(dark, "dark").download).not.toBe(dark.customAccent);
  expect(resolveAccent({ ...light, customAccent: "invalid" })).toBe(resolveAccent(defaultAppearance));
});
