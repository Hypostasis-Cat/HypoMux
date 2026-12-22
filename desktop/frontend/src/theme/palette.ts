import type { AppearanceSettings, ResolvedAppearance } from "./appearance.types";
import { accentColours, defaultAppearance, resolveAccent, validHex } from "./appearance.presets";

const rgb = (value: string) => [1, 3, 5].map(index => parseInt(value.slice(index, index + 2), 16));
const luminance = ([r, g, b]: number[]) => {
  const linear = (v: number) => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
  return 0.2126 * linear(r / 255) + 0.7152 * linear(g / 255) + 0.0722 * linear(b / 255);
};

// Adapt the rendered color without changing the user's saved swatch.
function readable(value: string, dark: boolean, minimum: number, surface = dark ? 0.022 : 0.95) {
  const channels = rgb(value);
  const contrast = (v: number) => (Math.max(v, surface) + 0.05) / (Math.min(v, surface) + 0.05);
  if (contrast(luminance(channels)) >= minimum) return value;
  const target = dark ? 255 : 0;
  for (let step = 1; step <= 20; step++) {
    const candidate = channels.map(c => Math.round(c + (target - c) * step / 20));
    if (contrast(luminance(candidate)) >= minimum) return "#" + candidate.map(channel => channel.toString(16).padStart(2, "0")).join("");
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
    const base = settings.builtinBackground === "dawn" ? (dark ? 0.91 : 0.52) : (dark ? 0.28 : 0.75);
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

// The same pair is shown on the palette tile, in the preview and on the chart.
// Thin lines need more separation from each other and from the dark grid.
export function curveColors(accent: string, upload: string, mode: ResolvedAppearance) {
  const dark = mode === "dark";
  const minimum = dark ? 5.5 : 3.25;
  return { download: readable(accent, dark, minimum), upload: readable(upload, dark, minimum) };
}

export function appearanceColors(settings: AppearanceSettings, mode: ResolvedAppearance) {
  const dark = mode === "dark";
  const accent = resolveAccent(settings);
  const upload = validHex(settings.uploadColor) ? settings.uploadColor : defaultAppearance.uploadColor;
  const { download: downColor, upload: upColor } = curveColors(accent, upload, mode);
  // Lift a dark preset just enough for a filled control. Custom swatches
  // retain the chosen fill and get a contrasting edge when necessary.
  const fill = !dark || settings.accentPreset === "custom" ? accent
    : settings.accentPreset === "graphite" ? "#D3DCE9" : readable(accent, true, 3.1);
  const tone = luminance(rgb(fill));
  const darkText = tone >= 0.2;
  // Near the crossover a mid-tone accent can fail against both text colors.
  // On very dark or light fills, reverse the hover tint so it stays visible.
  const primary = darkText ? fill : readable(fill, false, 4.5, 1);
  const lighten = darkText ? tone < 0.6 : tone < 0.05;
  // Compare the rendered colors. Two distinct custom choices can converge
  // after contrast correction, particularly on a dark workspace.
  const downChannels = rgb(downColor);
  const similar = Math.hypot(...rgb(upColor).map((channel, i) => channel - downChannels[i])) < 64;
  return {
    foreground: darkText ? "#08111f" : "#ffffff",
    primary,
    shade: lighten ? "#ffffff" : "#000000",
    needsEdge: dark ? tone < 0.1 : tone > 0.45,
    highlight: readable(accent, dark, dark ? 6 : 4.6),
    download: downColor,
    upload: upColor,
    dashedUpload: similar,
  };
}

type ThemeOptions = Pick<AppearanceSettings, "accentPreset" | "uploadColor" | "baseChroma" | "radius" | "formRadius">;

export const themeOptions = [
  { id: "hypomux", zh: "晴空", en: "Sky", uploadColor: "#9055ed", baseChroma: 0, radius: 14, formRadius: 12 },
  { id: "purple", zh: "紫藤", en: "Wisteria", uploadColor: "#008484", baseChroma: 16, radius: 16, formRadius: 12 },
  { id: "jade", zh: "青竹", en: "Jade", uploadColor: "#4C65CF", baseChroma: 26, radius: 14, formRadius: 10 },
  { id: "clay", zh: "赤陶", en: "Clay", uploadColor: "#246FA4", baseChroma: 22, radius: 12, formRadius: 9 },
  { id: "camellia", zh: "山茶", en: "Camellia", uploadColor: "#AC6B12", baseChroma: 28, radius: 18, formRadius: 13 },
  { id: "graphite", zh: "石墨", en: "Graphite", uploadColor: "#00808A", baseChroma: 8, radius: 10, formRadius: 8 },
] as const;

export type ThemeOption = typeof themeOptions[number];

export function themePatch(theme: ThemeOption): ThemeOptions {
  const { id, uploadColor, baseChroma, radius, formRadius } = theme;
  return { accentPreset: id, uploadColor, baseChroma, radius, formRadius };
}

export const matchingTheme = (settings: AppearanceSettings) => themeOptions.find(
  theme => accentColours[theme.id].toLowerCase() === resolveAccent(settings).toLowerCase()
    && settings.uploadColor.toLowerCase() === theme.uploadColor.toLowerCase() && settings.baseChroma === theme.baseChroma
    && settings.radius === theme.radius && settings.formRadius === theme.formRadius,
);
