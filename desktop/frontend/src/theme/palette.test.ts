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

it("keeps paired download and upload curves distinct and legible in both modes", () => {
  expect(new Set(themeOptions.map(theme => theme.id)).size).toBe(themeOptions.length);
  for (const theme of themeOptions) {
    const settings = { ...defaultAppearance, ...themePatch(theme) };
    expect(matchingTheme({ ...settings, uploadColor: theme.uploadColor.toUpperCase() })).toBe(theme);
    for (const mode of ["light", "dark"] as const) {
      const colors = appearanceColors(settings, mode);
      expect(colors.dashedUpload, theme.id + " " + mode).toBe(false);
      expect(colors.download).not.toBe(colors.upload);
    }
    expect(Object.keys(themePatch(theme)).sort()).toEqual(["accentPreset", "baseChroma", "formRadius", "radius", "uploadColor"]);
  }
});

it("uses silver controls on graphite black without changing the light palette or a custom swatch", () => {
  const profile = { ...defaultAppearance, accentPreset: "graphite" as const };
  const custom = { ...profile, accentPreset: "custom" as const, customAccent: resolveAccent(profile) };
  expect(appearanceColors(profile, "dark")).toMatchObject({ primary: "#D3DCE9", foreground: "#08111f" });
  expect(appearanceColors(profile, "light").primary).toBe(custom.customAccent);
  expect(appearanceColors(custom, "dark").primary).toBe(custom.customAccent);
});

it("still resolves retired palettes without offering them in the theme picker", () => {
  const legacy = { system: "#0F6CBD", cyan: "#087E8B", rose: "#d63675", orange: "#B95C18", green: "#2E7D59" } as const;
  for (const accentPreset of Object.keys(legacy) as (keyof typeof legacy)[]) {
    const settings = { ...defaultAppearance, accentPreset };
    expect(resolveAccent(settings)).toBe(legacy[accentPreset]);
    expect(matchingTheme(settings)).toBeUndefined();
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

it("distinguishes close or identical traffic colors without replacing the user's selection", () => {
  const custom = { ...defaultAppearance, accentPreset: "custom" as const, customAccent: "#1f65dd", uploadColor: "#1f65dd" };
  expect(appearanceColors(custom, "light")).toMatchObject({ dashedUpload: true, download: "#1f65dd", upload: "#1f65dd" });
  expect(appearanceColors({ ...custom, customAccent: "#241330", uploadColor: "#333333" }, "dark").dashedUpload).toBe(true);
  for (const mode of ["light", "dark"] as const) {
    expect(appearanceColors(defaultAppearance, mode).dashedUpload).toBe(false);
  }
});

it("keeps primary labels legible at rest, on hover and on press for presets and custom colors", () => {
  const channels = (hex: string) => [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16) / 255);
  const lightness = (rgb: number[]) => rgb.reduce((sum, channel, i) => {
    const linear = channel <= 0.04045 ? channel / 12.92 : ((channel + 0.055) / 1.055) ** 2.4;
    return sum + linear * [0.2126, 0.7152, 0.0722][i];
  }, 0);
  const greys = Array.from({ length: 256 }, (_, i) => "#" + i.toString(16).padStart(2, "0").repeat(3));
  const presets = themeOptions.map(theme => ({ ...defaultAppearance, ...themePatch(theme) }));
  const swatches = [...presets.map(resolveAccent), ...greys, "#f6e400", "#17002a", "#00beef", "#dd3456"];
  const customSettings = swatches.map(customAccent => ({ ...defaultAppearance, accentPreset: "custom" as const, customAccent }));
  for (const settings of [...presets, ...customSettings]) {
    for (const mode of ["light", "dark"] as const) {
      const { foreground, primary, shade } = appearanceColors(settings, mode);
      const text = lightness(channels(foreground));
      const target = channels(shade);
      for (const tint of [0, 0.09, 0.16]) {
        const fill = lightness(channels(primary).map((value, i) => value * (1 - tint) + target[i] * tint));
        const contrast = (Math.max(text, fill) + 0.05) / (Math.min(text, fill) + 0.05);
        expect(contrast, [mode, settings.accentPreset, primary, tint].join(" ")).toBeGreaterThanOrEqual(4.5);
      }
    }
  }
  const custom = { ...defaultAppearance, accentPreset: "custom" as const, customAccent: "#ffffff" };
  expect(appearanceColors(custom, "light").needsEdge).toBe(true);
  expect(appearanceColors(custom, "dark").needsEdge).toBe(false);
  expect(appearanceColors({ ...custom, customAccent: "#050505" }, "dark").needsEdge).toBe(true);
});
