import type { AccentPreset, AppearanceSettings } from "./appearance.types";

export const accentColours: Record<Exclude<AccentPreset, "custom">, string> = {
  hypomux: "#1674f5",
  purple: "#7455C3",
  jade: "#097863",
  clay: "#B74E30",
  camellia: "#AF3969",
  graphite: "#424E63",
  // Resolve retired accent IDs without changing a saved profile on launch.
  system: "#0F6CBD",
  cyan: "#087E8B",
  orange: "#B95C18",
  green: "#2E7D59",
  rose: "#d63675",
};

export const defaultAppearance: AppearanceSettings = {
  schemaVersion: 3,
  presetId: "aqua",
  mode: "light",
  accentPreset: "hypomux",
  customAccent: "#1677D2",
  uploadColor: "#9055ed",
  baseChroma: 0,
  fontFamily: "inter",
  formRadius: 12,
  cardGlow: true,
  interfaceStyle: "default",
  glassTransparency: 80,
  acrylicBlur: 0,
  glassBlur: 20,
  fieldOutline: false,
  monospaceNumbers: false,
  chartFill: 100,
  backgroundSource: "system",
  builtinBackground: "soft-dots",
  solidBackground: "#DCE4EA",
  gradientBackground: "linear-gradient(135deg, #CBD8E2 0%, #E9E3DA 52%, #C7D9E4 100%)",
  backgroundBrightness: 100,
  backgroundSaturation: 94,
  backgroundContrast: 100,
  backgroundOverlay: 26,
  backgroundBlur: 0,
  backgroundScale: "cover",
  backgroundAlignment: "center",
  density: "standard",
  radius: 14,
  motion: "standard",
  notificationPlacement: "top",
};

export const validHex = (value: unknown): value is string =>
  typeof value === "string" && /^#[0-9a-f]{6}$/i.test(value);

export const resolveAccent = (settings: AppearanceSettings) => {
  const color = settings.accentPreset === "custom" ? settings.customAccent : accentColours[settings.accentPreset];
  return validHex(color) ? color : accentColours.hypomux;
};
