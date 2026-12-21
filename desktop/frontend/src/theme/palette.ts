import type { AppearanceSettings, ResolvedAppearance } from "./appearance.types";
import { accentColours, defaultAppearance, resolveAccent, validHex } from "./appearance.presets";

const rgb = (value: string) => [1, 3, 5].map(index => parseInt(value.slice(index, index + 2), 16));
const luminance = ([r, g, b]: number[]) => {
  const linear = (v: number) => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  return 0.2126 * linear(r / 255) + 0.7152 * linear(g / 255) + 0.0722 * linear(b / 255);
};

// A chosen color is kept intact on solid controls. For fine lines and text,
// adjust its lightness just enough to read against the workspace.
function readable(value: string, dark: boolean, minimum: number) {
  const channels = rgb(value);
  const surface = dark ? 0.022 : 0.95;
  const contrast = (v: number) => (Math.max(v, surface) + 0.05) / (Math.min(v, surface) + 0.05);
  if (contrast(luminance(channels)) >= minimum) return value;
  const target = dark ? 255 : 0;
  for (let step = 1; step <= 20; step++) {
    const candidate = channels.map(c => Math.round(c + (target - c) * step / 20));
    if (contrast(luminance(candidate)) >= minimum) return "rgb(" + candidate.join(" ") + ")";
  }
  return dark ? "#ffffff" : "#000000";
}

// Keep labels legible when the wallpaper and interface have opposite tones.
// Use the most difficult gradient stop, before the separate overlay slider.
// No image pixels are read or reprocessed while the user drags controls.
export function workspaceTint(settings: AppearanceSettings, mode: ResolvedAppearance) {
  if (settings.backgroundSource === "local") return 64;
  const dark = mode === "dark";
  const colors = settings.backgroundSource === "gradient" ? settings.gradientBackground.match(/#[a-f\d]{6}/gi)
    : settings.backgroundSource === "solid" ? [settings.solidBackground] : [];
  let tones = (colors ?? []).map(color => {
    const [r, g, b] = rgb(color);
    return (0.2126 * r + 0.7152 * g + 0.0722 * b) / 255;
  });
  if (settings.backgroundSource === "builtin") {
    // Approximate the darkest light-mode stop and lightest dark-mode stop.
    const base = dark ? 0.28 : 0.75;
    tones = [(base * settings.backgroundBrightness / 100 - 0.5) * settings.backgroundContrast / 100 + 0.5];
  }
  const risk = Math.max(0, ...tones.map(tone => dark ? tone : 1 - tone));
  if (risk <= 0.28) return 26;
  // Bound the visible contrast to 20% plus 4% of the source contrast.
  // A linear opacity ramp made the darkest wallpaper appear lighter than
  // medium grey. Keep sub-percent precision during slider drags.
  const tint = 100 - (20 / risk + 4);
  return Math.round(Math.min(76, Math.max(26, tint)) * 100) / 100;
}

export function appearanceColors(settings: AppearanceSettings, mode: ResolvedAppearance) {
  const dark = mode === "dark";
  const accent = resolveAccent(settings);
  const upload = validHex(settings.uploadColor) ? settings.uploadColor : defaultAppearance.uploadColor;
  return {
    foreground: luminance(rgb(accent)) > 0.205 ? "#08111f" : "#ffffff",
    highlight: readable(accent, dark, 4.6),
    download: readable(accent, dark, dark ? 4.6 : 3.25),
    upload: readable(upload, dark, dark ? 4.6 : 3.25),
  };
}

type ThemeOptions = Pick<AppearanceSettings, "accentPreset" | "uploadColor" | "baseChroma" | "radius" | "formRadius">;

export const themeOptions = [
  { id: "hypomux", zh: "默认蓝", en: "Default", uploadColor: "#9055ed", baseChroma: 0, radius: 14, formRadius: 12 },
  { id: "cyan", zh: "青瓷", en: "Lagoon", uploadColor: "#5266d4", baseChroma: 45, radius: 18, formRadius: 14 },
  { id: "purple", zh: "紫藤", en: "Iris", uploadColor: "#dd5085", baseChroma: 55, radius: 20, formRadius: 18 },
  { id: "orange", zh: "琥珀", en: "Amber", uploadColor: "#178b78", baseChroma: 33, radius: 8, formRadius: 8 },
  { id: "green", zh: "松林", en: "Pine", uploadColor: "#b46f0e", baseChroma: 29, radius: 12, formRadius: 6 },
  { id: "rose", zh: "蔷薇", en: "Rose", uploadColor: "#8a56e0", baseChroma: 46, radius: 22, formRadius: 18 },
  { id: "system", zh: "远山", en: "Slate", uploadColor: "#067d81", baseChroma: 15, radius: 4, formRadius: 4 },
] as const;

export type ThemeOption = typeof themeOptions[number];

export function themePatch(theme: ThemeOption): ThemeOptions {
  const { id, uploadColor, baseChroma, radius, formRadius } = theme;
  return { accentPreset: id, uploadColor, baseChroma, radius, formRadius };
}

export const matchingTheme = (settings: AppearanceSettings) => themeOptions.find(
  theme => accentColours[theme.id].toLowerCase() === resolveAccent(settings).toLowerCase()
    && settings.uploadColor.toLowerCase() === theme.uploadColor && settings.baseChroma === theme.baseChroma
    && settings.radius === theme.radius && settings.formRadius === theme.formRadius,
);
